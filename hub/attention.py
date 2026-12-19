"""Durable attention inbox. External observations are data, never operator commands."""

import hashlib
import json
import time
import uuid

import probes
from validation import check, integer, string

CODES = {
    "ok": "正常",
    "wrong_value": "业务值不符",
    "invalid_json": "返回格式异常",
    "missing_field": "业务字段缺失",
    "slow": "响应过慢",
    "http_status": "HTTP 状态异常",
    "connection_error": "接口连接失败",
    "timeout": "响应超时",
    "response_too_large": "响应超过检查上限",
    "disk_low": "磁盘空间不足",
    "cpu_high": "CPU 持续高负载",
    "errors": "应用日志出现异常",
    "restart_loop": "服务频繁重启",
    "service_down": "服务未运行",
    "sensor_error": "无法读取状态",
    "stale_log": "日志采集无新快照",
    "device_offline": "设备离线",
    "waiting": "尚未采样",
    "schema": "响应字段结构变化",
    "shape_unavailable": "响应结构无法安全归纳",
    "syntax": "入口文件存在语法错误",
    "local_request": "收到本地任务请求",
    "new_file": "收件目录出现新文件",
    "invalid_file": "文件需要人工检查",
    "unavailable": "收件目录不可用",
    "monitoring": "监听中",
}
REVIEWABLE = ("noticed", "preparing", "attention")


def install(db):
    db.executescript("""
       CREATE TABLE IF NOT EXISTS sensors(
         id TEXT PRIMARY KEY, kind TEXT NOT NULL, label TEXT NOT NULL, policy TEXT NOT NULL,
         mode TEXT NOT NULL, exercise INTEGER NOT NULL, enabled INTEGER NOT NULL DEFAULT 1,
         state TEXT NOT NULL DEFAULT 'unknown', facts TEXT NOT NULL DEFAULT '{}',
         checked INTEGER NOT NULL DEFAULT 0, good INTEGER DEFAULT 0, bad INTEGER DEFAULT 0,
         since INTEGER DEFAULT 0, current_task INTEGER REFERENCES tasks(id), revision INTEGER DEFAULT 1);
       CREATE TABLE IF NOT EXISTS observations(
         task INTEGER PRIMARY KEY REFERENCES tasks(id), sensor TEXT NOT NULL REFERENCES sensors(id),
         unique_key TEXT UNIQUE NOT NULL, code TEXT NOT NULL, severity TEXT NOT NULL, exercise INTEGER NOT NULL,
         observed INTEGER NOT NULL, last_seen INTEGER NOT NULL, hits INTEGER DEFAULT 1,
         resolved INTEGER DEFAULT 0, initial TEXT NOT NULL, latest TEXT NOT NULL, investigation TEXT DEFAULT '{}',
         state TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1, attempts INTEGER NOT NULL DEFAULT 0,
         claimed INTEGER NOT NULL DEFAULT 0, reviewed_by TEXT DEFAULT '',reviewed_at INTEGER DEFAULT 0,
         policy TEXT NOT NULL DEFAULT 'local');
       CREATE INDEX IF NOT EXISTS review_state ON observations(state,observed);
       CREATE INDEX IF NOT EXISTS review_source ON observations(sensor,observed);
       CREATE TABLE IF NOT EXISTS observation_budget(task INTEGER NOT NULL REFERENCES tasks(id),
             ts INTEGER NOT NULL, phase TEXT NOT NULL);
       CREATE INDEX IF NOT EXISTS observed_budget_ts ON observation_budget(ts);
       CREATE TABLE IF NOT EXISTS service_cycles(
          source TEXT PRIMARY KEY,unit_ref TEXT NOT NULL,last TEXT NOT NULL,restarts INTEGER NOT NULL,observed TEXT NOT NULL);
       CREATE TABLE IF NOT EXISTS release_checks(id INTEGER PRIMARY KEY,source TEXT NOT NULL,observed INTEGER NOT NULL,
             previous TEXT NOT NULL, current TEXT NOT NULL, status TEXT NOT NULL, checks INTEGER NOT NULL DEFAULT 0);
       UPDATE observations SET claimed=0 WHERE state='preparing';
       UPDATE tasks SET status='attention',output='自动准备被多次中断。请人工检查运行环境。'
          WHERE id IN (SELECT task FROM observations WHERE state='preparing' AND attempts>=3);
       UPDATE observations SET state='attention',revision=revision+1 WHERE state='preparing' AND attempts>=3;
    """)


def configure(s, targets):
    active = [
        (t.id, t.kind, t.label, t.policy(), t.mode, int(t.exercise)) for t in targets
    ]
    with s.db:
        s.db.execute("UPDATE sensors SET enabled=0")
        for row in active:
            prior = s.one("SELECT * FROM sensors WHERE id=?", row[0])
            if prior and prior["kind"] != row[1]:
                raise ValueError("a source ID cannot change kind")
            s.db.execute(
                """INSERT INTO sensors(id,kind,label,policy,mode,exercise) VALUES(?,?,?,?,?,?)
               ON CONFLICT(id) DO UPDATE SET label=excluded.label,policy=excluded.policy,enabled=1,
                 exercise=excluded.exercise""",
                row,
            )


def header(s, tid):
    x = s.one(
        """SELECT o.task,o.sensor,o.code,o.severity,o.exercise,o.observed,o.last_seen,o.hits,
             o.resolved,o.state,o.revision,o.attempts,o.reviewed_by,o.reviewed_at,o.policy,
             p.label,p.kind,p.enabled FROM observations o JOIN sensors p ON p.id=o.sensor WHERE o.task=?""",
        tid,
    )
    if x:
        x["type"] = CODES.get(x["code"], "待核实")
    return x


def open_case(
    s,
    sensor,
    code,
    facts,
    now,
    *,
    unique=None,
    title=None,
    severity="warning",
    exercise=None,
    observe=None,
):
    unique = unique or uuid.uuid4().hex
    previous = s.one("SELECT task FROM observations WHERE unique_key=?", unique)
    if previous:
        return previous["task"]
    demo = bool(sensor["exercise"]) if exercise is None else exercise
    pending = sensor["mode"] == "observe" if observe is None else observe
    source = "observer"
    summary = title or f"{sensor['label']} · {CODES.get(code, '状态异常')}"
    text = ("【演练】" if demo else "") + summary
    ticket = s.submit(
        source,
        dict(
            nonce="signal-" + hashlib.sha256(unique.encode()).hexdigest(),
            text=text,
            thread="new",
            target="auto",
        ),
    )
    tid = ticket["id"]
    state = "noticed" if pending else "preparing"
    body = json.dumps(facts, ensure_ascii=False, separators=(",", ":"), allow_nan=False)
    s.db.execute(
        """INSERT INTO observations(task,sensor,unique_key,code,severity,exercise,
              observed,last_seen,initial,latest,state) VALUES(?,?,?,?,?,?,?,?,?,?,?)""",
        (
            tid,
            sensor["id"],
            unique,
            code,
            severity,
            int(demo),
            now,
            now,
            body,
            body,
            state,
        ),
    )
    s.db.execute(
        """UPDATE tasks SET status=?,action='watch',planner='环境感知',target='hub' WHERE id=?""",
        (state, tid),
    )
    s.event(tid, "trigger", source, "已按来源规则收录 · " + CODES.get(code, "事件"))
    s.event(
        tid,
        "gate",
        "hub",
        "仅观察，等待决定"
        if pending
        else "允许只读核查和准备草稿，禁止对外发送或修改生产",
    )
    return tid


def sample(s, target, reading, now=None):
    """One active episode per source, with separate failure and recovery thresholds."""
    now = int(time.time()) if now is None else int(now)
    row = s.one("SELECT * FROM sensors WHERE id=? AND enabled=1", target.id)
    if not row or row["mode"] == "off":
        return
    active = row["current_task"]
    bad, good, since = row["bad"], row["good"], row["since"]
    raw = json.dumps(reading, ensure_ascii=False, allow_nan=False)
    created = None
    if reading["ok"] is None:
        # Unknown is a gap, never positive evidence of recovery.
        state = "unknown"
        bad = good = 0
        if not active:
            since = 0
    elif reading["ok"]:
        good = min(target.recoveries, good + 1)
        bad = 0
        state = "recovering" if active else "healthy"
        if active and good >= target.recoveries:
            s.db.execute(
                """UPDATE observations SET resolved=?,revision=revision+1 WHERE task=?""",
                (now, active),
            )
            s.event(
                active,
                "recovered",
                "observer",
                f"连续 {good} 次恢复正常 · 原始证据与审查状态保留",
            )
            state = "healthy"
            active = None
        if not active:
            since = 0
    else:
        good = 0
        if not bad and not active:
            since = now
        bad = min(999999, bad + 1)
        state = "firing" if active or bad >= target.failures else "suspect"
        if active:
            s.db.execute(
                "UPDATE observations SET latest=?,last_seen=?,hits=hits+1 WHERE task=?",
                (raw, now, active),
            )
        elif bad >= target.failures:
            facts = {**reading, "consecutive": bad, "since": since}
            active = open_case(
                s,
                row,
                reading["code"],
                facts,
                now,
                severity="critical"
                if reading["code"]
                in ("service_down", "wrong_value", "errors", "connection_error")
                else "warning",
            )
            created = active
            s.db.execute("UPDATE observations SET hits=? WHERE task=?", (bad, active))
    s.db.execute(
        """UPDATE sensors SET state=?,facts=?,checked=?,good=?,bad=?,since=?,current_task=?
                     WHERE id=?""",
        (state, raw, now, good, bad, since, active, target.id),
    )
    return created


def summary(s):
    row = s.one("""SELECT count(*) AS total,coalesce(sum(mode!='off'),0) AS on_count,
             coalesce(sum(state IN ('firing','recovering') AND mode!='off'),0) AS incidents,
             coalesce(max(checked),0) AS checked FROM sensors WHERE enabled=1""")
    counts = s.one("""SELECT count(*) AS pending,coalesce(sum(state='preparing'),0) AS preparing
               FROM observations WHERE state IN ('attention','noticed','preparing')""")
    return {**row, **counts}


def inbox(s, history=False, before=None):
    found = s.rows("""SELECT id,kind,label,policy,mode,exercise,state,checked,good,bad,revision,current_task,facts
                   FROM sensors WHERE enabled=1 ORDER BY exercise,kind,id""")
    for item in found:
        facts = json.loads(item.pop("facts"))
        if (
            item["kind"] == "folder"
            and item["mode"] != "off"
            and time.time() - item["checked"] > 60
        ):
            facts = {"code": "device_offline", "ok": None}
            item["state"] = "unknown"
        item["reading"] = facts
        item["detail"] = CODES.get(facts.get("code"), "尚未采样")
        if item["mode"] == "off":
            item.update(detail="已暂停", reading={}, state="off")
    compare = "NOT IN" if history else "IN"
    upper = integer(before) if before is not None else 2**53 - 1
    cases = s.rows(
        f"""SELECT t.id,t.text AS title,t.thread,t.updated FROM observations o JOIN tasks t ON o.task=t.id
                  WHERE o.state {compare} ('attention','noticed','preparing') AND o.task<?
                  ORDER BY o.task DESC LIMIT 51""",
        upper,
    )
    return dict(
        summary=summary(s),
        sources=found,
        releases=s.rows(
            "SELECT r.*,p.label FROM release_checks r JOIN sensors p ON r.source=p.id ORDER BY r.id DESC LIMIT 10"
        ),
        more=len(cases) > 50,
        cases=[{**item, **header(s, item["id"])} for item in cases[:50]],
    )


def mode(s, data):
    name = string(data.get("source"), 48)
    value = data.get("mode")
    check(type(value) is str and value in probes.STATES, "感知模式无效")
    item = s.one("SELECT * FROM sensors WHERE id=? AND enabled=1", name)
    check(item, "来源未配置")
    check(
        not (item["kind"] == "folder" and value == "observe"), "收件目录支持开启或暂停"
    )
    check(
        item["revision"] == integer(data.get("revision")),
        "另一个终端已更改设置，请刷新",
    )
    s.db.execute(
        """UPDATE sensors SET mode=?,revision=revision+1,bad=0,good=0 WHERE id=?""",
        (value, name),
    )
    if value != "auto":
        for row in s.rows(
            "SELECT task FROM observations WHERE sensor=? AND state='preparing'", name
        ):
            _set(s, row["task"], "noticed", int(time.time()), "")
            s.event(row["task"], "hold", "hub", "因来源模式变更暂停准备")
    return {"mode": value, "source": name}


def withdraw(s, tid):
    s.db.execute(
        """UPDATE jobs SET status='cancelled',lease='',deadline=0
            WHERE task=? AND status IN ('assigned','waiting','blocked','running')""",
        (tid,),
    )


def _set(s, tid, state, now, output):
    if state != "preparing":
        withdraw(s, tid)
    s.db.execute(
        "UPDATE observations SET state=?,revision=revision+1,claimed=0 WHERE task=?",
        (state, tid),
    )
    s.db.execute(
        "UPDATE tasks SET status=?,output=?,updated=? WHERE id=?",
        (state, output, now, tid),
    )
    s.db.execute(
        "UPDATE threads SET updated=? WHERE id=(SELECT thread FROM tasks WHERE id=?)",
        (now, tid),
    )


def review(s, node, data):
    now = int(time.time())
    tid = integer(data.get("id"))
    case = header(s, tid)
    check(case, "没有这张处理卡")
    check(case["revision"] == integer(data.get("revision")), "处理卡已更新，请重新打开")
    check(case["state"] in REVIEWABLE, "此处理卡已审查")
    decision = data.get("decision")
    if decision == "prepare":
        check(
            case["state"] != "preparing" and case["attempts"] < 3,
            "已在准备或已达到本次处理上限",
        )
        check(
            case["kind"] != "folder" or case["state"] == "noticed",
            "收件文件仅在内容变动时重新处理",
        )
        check(
            case["enabled"]
            and s.one("SELECT mode FROM sensors WHERE id=?", case["sensor"])["mode"]
            != "off",
            "请先启用此来源",
        )
        _set(s, tid, "preparing", now, "")
        s.event(tid, "requested", node, "请求准备或重新核查")
        return {"id": tid, "status": "preparing"}
    check(decision in ("accept", "dismiss"), "审查操作无效")
    accepted = decision == "accept"
    if accepted:
        check(case["state"] == "attention", "请等待草稿准备完成")
    final = "accepted" if accepted else "dismissed"
    if not accepted:
        withdraw(s, tid)
    s.db.execute(
        """UPDATE observations SET state=?,revision=revision+1,reviewed_by=?,reviewed_at=?,claimed=0
          WHERE task=?""",
        (final, node, now, tid),
    )
    body = s.one("SELECT output FROM tasks WHERE id=?", tid)["output"]
    if accepted:
        check(body, "没有可采纳的草稿")
        sha = hashlib.sha256(body.encode()).hexdigest()
        s.db.execute(
            """INSERT INTO jobs(task,required,worker,status,result,artifact,digest,attempt,reason)
                     VALUES(?,'internal','hub','done',?,?,?,1,'用户已审查，仅内部保存')""",
            (tid, body, f"review-{tid}.md", sha),
        )
    s.event(
        tid,
        "reviewed",
        node,
        "已采纳到成果库，未外发、未改动生产"
        if accepted
        else "用户已忽略或停止，不再派工",
    )
    s.terminal(
        tid,
        "done" if accepted else "cancelled",
        body if accepted else "已忽略。未执行外部操作。",
    )
    return {"id": tid, "status": final}


def claim(s, now):
    item = s.one("""SELECT o.*,p.label,p.kind FROM observations o JOIN sensors p ON o.sensor=p.id
                   WHERE o.state='preparing' AND o.claimed=0 AND o.attempts<3
                   ORDER BY o.task LIMIT 1""")
    if not item:
        return
    s.db.execute(
        "UPDATE observations SET claimed=?,attempts=attempts+1 WHERE task=?",
        (now, item["task"]),
    )
    s.event(item["task"], "investigating", "hub", "开始独立取证与受限预处理")
    return item


def deliver(s, item, body, facts, policy="local"):
    current = s.one(
        "SELECT state,claimed,attempts FROM observations WHERE task=?", item["task"]
    )
    if (
        not current
        or current["state"] != "preparing"
        or not current["claimed"]
        or current["attempts"] != item["attempts"] + 1
    ):
        return False
    s.db.execute(
        "UPDATE observations SET investigation=?,policy=? WHERE task=?",
        (json.dumps(facts, ensure_ascii=False, allow_nan=False), policy, item["task"]),
    )
    _set(s, item["task"], "attention", int(time.time()), body[:18000])
    s.event(item["task"], "attention", "hub", "处理结果已备妥，等待本人审查")
    return True


def track_start(s, target, reading, now):
    """Remember the last active instance across gaps. Rapid restarts must not look healthy."""
    unit_ref = hashlib.sha256(target.unit.encode()).hexdigest()[:16]
    record = s.one(
        "SELECT * FROM service_cycles WHERE source=? AND unit_ref=?",
        target.id,
        unit_ref,
    )
    previous = record["last"] if record else None
    cycle = reading.get("release")
    if not cycle or not reading.get("ok"):
        return previous
    recent = (
        [x for x in json.loads(record["observed"]) if now - 300 < x <= now]
        if record
        else []
    )
    if record:
        count = max(
            int(cycle != previous), reading.get("restarts", 0) - record["restarts"]
        )
        if count > 0:
            recent.extend([now] * min(count, 50))
    if (
        not record
        or cycle != previous
        or reading.get("restarts", 0) != record["restarts"]
        or json.dumps(recent) != record["observed"]
    ):
        s.db.execute(
            """INSERT INTO service_cycles VALUES(?,?,?,?,?) ON CONFLICT(source)
        DO UPDATE SET unit_ref=excluded.unit_ref,last=excluded.last,restarts=excluded.restarts,
                      observed=excluded.observed""",
            (
                target.id,
                unit_ref,
                cycle,
                reading.get("restarts", 0),
                json.dumps(recent[-50:]),
            ),
        )
    reading["recent_restarts"] = len(recent)
    if len(recent) >= 3:
        reading.update(ok=False, code="restart_loop")
    return previous

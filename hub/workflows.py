"""Persistent jobs and the data contracts between their steps.

Legacy one-tool jobs retain their old keys. Composite jobs use a stable ordinal
in jobs.required; the actual device requirement is stored separately.
"""

import hashlib
import json
import time

from plans import INPUT_TOOLS, TOOLS
from routing import LABELS

MAX_RETRIES = 4


def digest(text):
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def install(db):
    db.executescript("""
    CREATE TABLE IF NOT EXISTS workflow_steps(
        job INTEGER PRIMARY KEY REFERENCES jobs(id),
        task INTEGER NOT NULL REFERENCES tasks(id), pos INTEGER NOT NULL,
        tool TEXT NOT NULL, target TEXT NOT NULL, depends TEXT NOT NULL,
        finished INTEGER, attempts_before INTEGER DEFAULT 0, retries INTEGER DEFAULT 0,
        UNIQUE(task,pos));
    CREATE INDEX IF NOT EXISTS by_step ON workflow_steps(task,pos);
    """)


def create(store, task, steps, planner, preview):
    tid = task["id"]
    updated = store.db.execute(
        """UPDATE tasks SET action='workflow',target=?,planner=?,
        status=?,updated=? WHERE id=? AND status='planning'""",
        (
            task["requested"],
            planner,
            "review" if preview else "waiting",
            int(time.time()),
            tid,
        ),
    )
    if not updated.rowcount:
        return
    for n, step in enumerate(steps, 1):
        status = "blocked" if step.depends else "waiting"
        jid = store.db.execute(
            "INSERT INTO jobs(task,required,status) VALUES(?,?,?)",
            (tid, "flow:" + str(n), status),
        ).lastrowid
        store.db.execute(
            "INSERT INTO workflow_steps(job,task,pos,tool,target,depends) VALUES(?,?,?,?,?,?)",
            (jid, tid, n, step.tool, step.target, json.dumps(step.depends)),
        )
    store.event(tid, "planned", "hub", f"{planner} · {len(steps)} 个步骤")
    if preview:
        store.event(tid, "review", "hub", "等待确认计划，尚未派工")


def rows(store, tid):
    items = store.rows(
        """SELECT j.*,s.pos,s.tool,s.target,s.depends,s.finished,s.attempts_before,s.retries
        FROM jobs j JOIN workflow_steps s ON s.job=j.id WHERE j.task=? ORDER BY s.pos""",
        tid,
    )
    for item in items:
        item["depends"] = json.loads(item["depends"])
    return items


def public(store, task):
    items = rows(store, task["id"])
    info = []
    for j in items:
        data = {
            k: j[k]
            for k in (
                "id",
                "worker",
                "status",
                "reason",
                "started",
                "finished",
                "tool",
                "depends",
                "retries",
            )
        }
        data.update(
            required=j["target"],
            step=j["pos"],
            label=TOOLS[j["tool"]],
            attempt=j["attempt"] + j["attempts_before"],
            error=j["result"][:260] if j["status"] == "failed" else "",
            digest=j["digest"],
            artifact=j["artifact"] if task["status"] == "done" else "",
        )
        info.append(data)
    return info


def format_body(items):
    valid = [
        j
        for j in items
        if j["status"] == "done" and j["tool"] not in ("publish", "verify")
    ]
    title = "跨设备协作报告"
    if valid and all(j["tool"] == "selftest" for j in valid):
        title = "终端回归自测报告"
    elif valid and all(j["tool"] in INPUT_TOOLS for j in valid):
        title = "附件分析报告"
    sections = ["# " + title]
    for j in valid:
        sections.append(
            f"## {j['pos']}. {TOOLS[j['tool']]} · {LABELS[j['worker']]}\n\n"
            + j["result"]
        )
    return "\n\n".join(sections)


def fixture(task, job):
    values = [1 + x % 90 for x in hashlib.sha256(f"{task}:{job}".encode()).digest()[:3]]
    raw = "品类,数量\n" + "".join(
        f"{word},{n}\n" for word, n in zip(("甲", "乙", "丙"), values)
    )
    return raw, sum(values)


def prepare(store, job):
    steps = rows(store, job["task"])
    j = next(s for s in steps if s["id"] == job["id"])
    tool = j["tool"]
    job.update(action=tool, text=TOOLS[tool], step=j["pos"], required=j["target"])
    if tool not in INPUT_TOOLS:
        job.update(filename="", filetext="")
    if tool == "publish":
        transferred = store.one(
            """SELECT t.filetext FROM tasks t JOIN task_inputs i ON i.task=t.id
                  WHERE t.id=? AND i.kind='copy'""",
            job["task"],
        )
        job["filetext"] = transferred["filetext"] if transferred else format_body(steps)
    elif tool == "verify":
        prev = next(s for s in steps if s["pos"] == j["depends"][0])
        job.update(filetext=prev["result"], filename=prev["artifact"])
    elif tool == "selftest":
        job.update(filetext=fixture(j["task"], j["id"])[0], filename="check.csv")
    if tool in (*INPUT_TOOLS, "publish", "verify", "selftest"):
        job["input_digest"] = digest(job["filetext"])


def check_selftest(task, jid, value):
    raw, total = fixture(task, jid)
    try:
        stats = json.loads(value)
        if not isinstance(stats, dict):
            return None
        actual = stats.get("analysis")
        if (
            not isinstance(actual, str)
            or f"| 数量 | 3 | 0 | {total} |" not in actual
            or stats.get("primes") != 9592
            or stats.get("source") != digest(raw)
            or stats.get("file") != digest(actual)
        ):
            return None
    except (TypeError, ValueError, RecursionError, UnicodeError):
        return None
    return (
        "**4 项检查通过**\n\n"
        f"- CSV 统计 · 3 行，合计 {total}，与协调端独立计算一致\n"
        "- UTF-8 附件 · SHA-256 与输入一致\n"
        "- 素数筛 · 100,000 以内共 9,592 个素数\n"
        "- Markdown · 已在临时目录写入、回读并核对摘要"
    )


def accept(store, j, value, proof):
    """Verify the operation-specific result before unblocking any downstream jobs."""
    req = store.one(
        """SELECT j.id,j.task,t.filename,t.filetext FROM jobs j JOIN tasks t ON t.id=j.task
        WHERE j.id=?""",
        j["id"],
    )
    prepare(store, req)
    tool = req["action"]

    def fail(reason):
        store.finish_job(j, "failed", reason)

    artifact = ""
    checksum = ""
    if req.get("input_digest") and proof.get("input_digest") != req["input_digest"]:
        return fail("输入校验失败，未接受结果")
    if tool == "publish":
        checksum = digest(value)
        if value != req["filetext"] or proof.get("digest") != checksum:
            return fail("保存文件与已验收的上游结果不一致")
        artifact = f"task-{j['task']}-{j['worker']}.md"
    elif tool == "verify":
        if value != req["input_digest"]:
            return fail("接收端复核失败，报告暂不交付")
        value = "已复核交付文件 · SHA-256 一致"
    elif tool == "hash":
        if req["input_digest"] not in value.splitlines():
            return fail("附件 SHA-256 与协调端不一致")
    elif tool == "analyze":
        tabular = req["filename"].lower().endswith((".csv", ".tsv"))
        if (tabular and "| 字段 | 非空 | 空值 |" not in value) or (
            not tabular and req["input_digest"] not in value
        ):
            return fail("文件统计缺少规定字段")
    elif tool == "system":
        if not all(word in value for word in ("CPU", "内存", "可用空间")):
            return fail("设备检查缺少规定字段")
    elif tool == "benchmark":
        if "348,513" not in value or "ms" not in value:
            return fail("基准结果无法核验")
    elif tool == "selftest":
        value = check_selftest(j["task"], j["id"], value)
        if not value:
            return fail("终端回归自测未通过，检查统计、摘要、素数与落盘")
    else:
        return fail("无法验收未知工具")
    store.finish_job(j, "done", value, artifact, checksum)


def advance(store, tid):
    t = store.one("SELECT status FROM tasks WHERE id=?", tid)
    if t["status"] in ("review", "cancelled", "done", "failed"):
        return
    items = rows(store, tid)
    ready = {j["pos"] for j in items if j["status"] == "done"}
    failures = [j for j in items if j["status"] == "failed"]
    for j in items:
        if j["status"] == "blocked" and set(j["depends"]).issubset(ready):
            store.db.execute("UPDATE jobs SET status='waiting' WHERE id=?", (j["id"],))
            j["status"] = "waiting"
            store.event(tid, "ready", "hub", f"步骤 {j['pos']} · 前置结果齐备")
    if len(ready) == len(items):
        saved = next((j for j in items if j["tool"] == "publish"), None)
        if saved and store.one(
            "SELECT 1 FROM task_inputs WHERE task=? AND kind='copy'", tid
        ):
            return store.terminal(
                tid,
                "done",
                f"文件已保存到 {LABELS[saved['worker']]}，原件与副本的 SHA-256 一致。",
            )
        return store.terminal(
            tid, "done", saved["result"] if saved else format_body(items)
        )
    active = any(j["status"] in ("running", "assigned") for j in items)
    if failures and not active and not any(j["status"] == "waiting" for j in items):
        errors = "\n".join(
            f"步骤 {j['pos']} · {TOOLS[j['tool']]} · {j['result'][:240]}"
            for j in failures
        )
        return store.terminal(
            tid, "failed", f"已保留 {len(ready)} 个完成步骤。\n" + errors
        )
    status = (
        "paused" if t["status"] == "paused" else ("running" if active else "waiting")
    )
    store.db.execute(
        "UPDATE tasks SET status=?,updated=? WHERE id=?",
        (status, int(time.time()), tid),
    )


def control(store, node, tid, operation, check):
    task = store.one("SELECT id,status,thread,action FROM tasks WHERE id=?", tid)
    check(task and task["action"] == "workflow", "此操作只适用于多步骤任务")
    status = task["status"]
    items = rows(store, tid)
    if operation == "pause":
        check(status in ("running", "waiting"), "当前无法暂停")
        # Leave claimed work alone. Unclaimed leases can be safely withdrawn.
        store.db.execute(
            """UPDATE jobs SET status='waiting',lease='',worker='',deadline=0,
          attempt=attempt-1,reason='',tried=substr(tried,1,max(0,length(tried)-length(worker)-1)) WHERE task=? AND status='assigned'""",
            (tid,),
        )
        status = "paused"
        detail = "暂停后续派工，已领取的步骤会继续完成"
    elif operation == "resume":
        check(status in ("paused", "review"), "计划已开始或已结束")
        detail = "已确认计划" if status == "review" else "恢复后续派工"
        status = "waiting"
    elif operation == "retry":
        check(status == "failed", "请在任务失败后重试")
        check(
            not store.one(
                """SELECT 1 FROM tasks WHERE thread=? AND id>?
             AND status NOT IN ('done','failed','cancelled')""",
                task["thread"],
                tid,
            ),
            "同一对话还有未完成的后续任务，请稍后重试",
        )
        failed = [j for j in items if j["status"] == "failed"]
        check(
            failed and all(j["retries"] < MAX_RETRIES for j in failed),
            "已达重试上限，请检查配置并新建任务",
        )
        for j in failed:
            store.db.execute(
                """UPDATE workflow_steps SET finished=NULL,attempts_before=attempts_before+?,
                       retries=retries+1 WHERE job=?""",
                (j["attempt"], j["id"]),
            )
            store.db.execute(
                """UPDATE jobs SET status='waiting',reason='',worker='',attempt=0,lease='',
                    started=0,deadline=0,result='',digest='',artifact='' WHERE id=?""",
                (j["id"],),
            )
        store.db.execute(
            "UPDATE feedback SET rating='clear',reason='',revision=revision+1 WHERE task=?",
            (tid,),
        )
        status = "waiting"
        detail = f"重试 {len(failed)} 个失败步骤，复用 {sum(j['status'] == 'done' for j in items)} 个结果"
    else:
        check(False, "未知的工作流操作")
    store.db.execute(
        "UPDATE tasks SET status=?,updated=?,output='' WHERE id=?",
        (status, int(time.time()), tid),
    )
    store.event(tid, operation, node, detail)
    advance(store, tid)
    return {
        "id": tid,
        "status": store.one("SELECT status FROM tasks WHERE id=?", tid)["status"],
    }


def evidence(store, jid, check):
    row = store.one(
        """SELECT j.task,j.status,j.worker,j.attempt,j.reason,j.result,j.digest,
             s.pos,s.tool,s.target,s.depends,s.attempts_before,t.status AS task_state
             FROM workflow_steps s JOIN jobs j ON s.job=j.id JOIN tasks t ON j.task=t.id
             WHERE j.id=?""",
        jid,
    )
    check(row, "步骤不存在")
    result = row["result"]
    if row["tool"] == "publish" and row["task_state"] != "done":
        result = "正在等待最终校验。"
    return dict(
        id=jid,
        step=row["pos"],
        title=TOOLS[row["tool"]],
        status=row["status"],
        worker=row["worker"] or row["target"],
        reason=row["reason"],
        depends=json.loads(row["depends"]),
        attempt=row["attempt"] + row["attempts_before"],
        result=result,
        digest=row["digest"],
    )

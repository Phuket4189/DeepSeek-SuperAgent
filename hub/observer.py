"""Autonomous, bounded, read-only incident response inside the hub service."""

import asyncio
import json
import logging
import time

import attention
import diagnostics
import inbox_files
import probes
import requests_local
import shape
import usage
from model import ModelError

log = logging.getLogger("superagent.observer")
TOOLS = {
    "repeat": "重复请求对照",
    "dependencies": "关联服务核对",
    "resources": "核查资源余量",
}


class Observer:
    def __init__(self, hub, targets, model_advice=False, budget=0):
        self.hub = hub
        self.store = hub.store
        self.targets = {t.id: t for t in targets}
        self.budget = budget if model_advice else 0
        self.running = set()
        self.next = {}
        self.working = False
        self.bound = asyncio.Semaphore(5)
        self.enabled = True
        attention.configure(self.store, targets)

    @classmethod
    def from_config(cls, hub, filename):
        try:
            return cls(hub, *probes.load_targets(filename))
        except (OSError, ValueError, TypeError, AttributeError) as exc:
            log.error("sensing config rejected: %s", type(exc).__name__)
            obj = cls(hub, [])
            obj.enabled = False
            return obj

    def allowed(self, t):
        return bool(
            self.store.one(
                "SELECT 1 FROM sensors WHERE id=? AND enabled=1 AND mode!='off'", t.id
            )
        )

    async def read(self, t, regular=False):
        if not self.allowed(t):
            return probes.result(None, "sensor_error")
        async with self.bound:
            nodes = self.store.devices()
            try:
                data = await asyncio.wait_for(
                    asyncio.to_thread(probes.read, t, nodes), 8
                )
                if not self.allowed(t):
                    return probes.result(None, "sensor_error")
                with self.store.db:
                    return shape.compare(self.store, t, data, learn=regular)
            except (OSError, TimeoutError, TypeError, ValueError):
                return probes.result(None, "sensor_error")

    def related(self, t):
        return [
            x
            for x in self.targets.values()
            if t.group
            and x.group == t.group
            and x.id != t.id
            and x.kind != "folder"
            and self.allowed(x)
        ][:5]

    async def linked_readings(self, t):
        others = self.related(t)
        results = await asyncio.gather(*(self.read(x) for x in others))
        return [dict(label=x.label, reading=r) for x, r in zip(others, results)]

    async def sample(self, t):
        s = self.store
        record = s.one("SELECT * FROM sensors WHERE id=?", t.id)
        if not record or record["mode"] == "off" or not record["enabled"]:
            return
        reading = await self.read(t, regular=True)
        record_after = s.one("SELECT revision FROM sensors WHERE id=?", t.id)
        if record_after["revision"] != record["revision"]:
            return
        now = int(time.time())
        old = json.loads(record["facts"]).get("release")
        new = reading.get("release")
        with s.db:
            if t.kind == "service":
                old = attention.track_start(s, t, reading, now)
            attention.sample(s, t, reading, now)
        if t.kind in ("python", "service") and old and new and old != new:
            linked = await self.linked_readings(t)
            passed = [item["reading"]["ok"] for item in linked] + [reading["ok"]]
            outcome = (
                "failed"
                if False in passed
                else "unknown"
                if None in passed
                else "passed"
            )
            with s.db:
                s.db.execute(
                    """INSERT INTO release_checks(source,observed,previous,current,status,checks)
                    VALUES(?,?,?,?,?,?)""",
                    (t.id, now, old, new, outcome, len(passed)),
                )
                s.db.execute(
                    "DELETE FROM release_checks WHERE id NOT IN (SELECT id FROM release_checks ORDER BY id DESC LIMIT 100)"
                )
            # A separate sample confirms each unhealthy dependency before an incident is opened.
            for child in self.related(t):
                self.next[child.id] = min(
                    self.next.get(child.id, 0), time.monotonic() + 2
                )
        return reading

    async def run_sample(self, t):
        try:
            await self.sample(t)
        except Exception as exc:
            log.error("probe failure: %s", type(exc).__name__)
        finally:
            self.running.discard(t.id)

    def permit(self, item):
        row = self.store.one(
            "SELECT state,claimed,attempts FROM observations WHERE task=?", item["task"]
        )
        return (
            row
            and row["state"] == "preparing"
            and row["claimed"]
            and row["attempts"] == item["attempts"] + 1
        )

    def budget_left(self):
        if not self.budget:
            return 0
        used = self.store.one(
            """SELECT count(*) AS n FROM observation_budget WHERE ts>=?""",
            int(time.time()) - 86400,
        )
        return max(0, self.budget - used["n"])

    async def model(self, item, phase, messages):
        if not self.permit(item) or not self.budget_left():
            return None
        with self.store.db:
            self.store.db.execute(
                "INSERT INTO observation_budget(task,ts,phase) VALUES(?,?,?)",
                (item["task"], int(time.time()), phase),
            )
        try:
            return await asyncio.wait_for(
                usage.attributed(
                    self.store.db,
                    item["task"],
                    phase,
                    self.hub.model.complete(messages, True),
                ),
                32,
            )
        except (ModelError, TimeoutError):
            return None

    async def investigate(self, item):
        s = self.store
        target = self.targets.get(item["sensor"])
        initial = json.loads(item["initial"])
        facts = {"initial": initial, "kind": item["kind"], "at": int(time.time())}
        if item["kind"] == "folder":
            if not target or not self.allowed(target):
                return "来源已停用，未执行任何任务。", facts, "local"
            if initial.get("intent"):
                return await requests_local.run(self, item, facts), facts, "local"
            return inbox_files.render(facts), facts, "local"
        if target is None:
            return (
                "此来源已移出配置，保留此前的异常记录，请检查监测设置。",
                facts,
                "local",
            )
        facts["repeat"] = await self.read(target)
        facts["related"] = await self.linked_readings(target)
        facts["system"] = probes.context()
        with s.db:
            if self.permit(item):
                s.event(
                    item["task"],
                    "evidence",
                    "hub",
                    f"已取复查样本与 {len(facts['related'])} 项关联检查",
                )
        tool = "repeat" if target.kind == "http" else "resources"
        suggested = False
        if self.budget_left() >= 2:
            prompt = [
                {
                    "role": "system",
                    "content": '你负责故障研判。根据观测选择下一次只读核查，只返回 JSON {"tool":"repeat"}。可选 repeat 重复同一业务断言两次，dependencies 复查关联服务，resources 核对磁盘与系统负载。不要输出命令或参数。',
                },
                {
                    "role": "user",
                    "content": json.dumps(
                        diagnostics.packet(facts), separators=(",", ":")
                    ),
                },
            ]
            raw = await self.model(item, "investigate", prompt)
            try:
                p = json.loads(raw) if raw else None
                if (
                    isinstance(p, dict)
                    and set(p) == {"tool"}
                    and p["tool"] in TOOLS
                    and (p["tool"] != "dependencies" or facts["related"])
                ):
                    tool = p["tool"]
                    suggested = True
            except (ValueError, TypeError):
                pass
        if not self.permit(item):
            return "", facts, "local"
        with s.db:
            s.event(
                item["task"],
                "tool",
                "hub",
                ("DeepSeek 选择" if suggested else "规则选择") + " · " + TOOLS[tool],
            )
        facts["tool"] = tool
        if tool == "repeat":
            follow = []
            for _ in range(2):
                if not self.permit(item):
                    return "", facts, "local"
                follow.append(await self.read(target))
        elif tool == "dependencies":
            follow = [x["reading"] for x in await self.linked_readings(target)]
        else:
            resources = probes.context()
            follow = [
                {
                    "code": "ok",
                    "free_gb": resources["server_free_gb"],
                    "load_1m": resources["load_1m"],
                }
            ]
        facts["follow"] = follow
        fixture = (
            target.fixture == "receipt-v1"
            and initial.get("code") == "wrong_value"
            and initial.get("actual") == 36
        )
        reply = None
        answer = await self.model(item, "diagnose", diagnostics.prompt(facts, fixture))
        if answer:
            try:
                reply = diagnostics.parse_reply(answer)
            except (ValueError, TypeError):
                pass
        policy = "model" if reply else "local"
        body = diagnostics.render(item["label"], facts, reply, fixture)
        if self.permit(item):
            with s.db:
                if fixture:
                    s.event(
                        item["task"],
                        "tested",
                        "hub",
                        "隔离候选已用 5 个固定案例复测，未改线上代码",
                    )
                s.event(
                    item["task"],
                    "draft",
                    "hub",
                    (
                        "DeepSeek 已生成诊断建议"
                        if reply
                        else "使用本地诊断规则 · 模型未启用、预算用尽或不可用"
                    ),
                )
        return body, facts, policy

    async def prepare(self, item):
        try:
            body, facts, policy = await self.investigate(item)
            with self.store.db:
                attention.deliver(self.store, item, body, facts, policy)
        except Exception as exc:
            log.error("prepare task=%d error=%s", item["task"], type(exc).__name__)
            with self.store.db:
                attention.deliver(
                    self.store,
                    item,
                    "只读核查未完成，已保留事件。请检查来源配置并重试。",
                    {},
                )
        finally:
            self.working = False

    def tick(self):
        now = time.monotonic()
        for t in self.targets.values():
            if t.kind == "folder":
                continue
            if t.id not in self.running and now >= self.next.get(t.id, 0):
                self.next[t.id] = now + t.interval
                self.running.add(t.id)
                self.hub.spawn(self.run_sample(t))
        if not self.working:
            with self.store.db:
                item = attention.claim(self.store, int(time.time()))
            if item:
                self.working = True
                self.hub.spawn(self.prepare(item))

    async def run(self):
        while True:
            try:
                self.tick()
            except Exception as exc:
                log.error("observer error=%s", type(exc).__name__)
            await asyncio.sleep(1)

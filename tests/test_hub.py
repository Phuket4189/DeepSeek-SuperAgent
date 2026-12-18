import asyncio
import hashlib
import json
import sys
import tempfile
import unittest
import uuid
from pathlib import Path
from unittest.mock import AsyncMock, patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
import db
from db import Store, UserError
from model import ModelError
from routing import LABELS, SYSTEMS, scope, simple_action
from server import Hub


class FakeModel:
    name = "fake-model"

    def __init__(self):
        self.plan = AsyncMock(return_value=("chat", "auto"))
        self.complete = AsyncMock(return_value="test result")


def metrics(node):
    return dict(
        os=SYSTEMS[node],
        version="test",
        protocol=1,
        cores={"mac": 8, "linux": 20, "windows": 12}[node],
        load=10,
        ram_mb=8192,
        free_gb=24,
        gpu="Test discrete GPU" if node == "windows" else "",
        tools=["system", "benchmark", "hash", "document", "chat", "analyze", "report"],
    )


def proof(job, **values):
    return dict(id=job["id"], lease=job["lease"], **values)


class TestHub(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.path = Path(self.tmp.name) / "hub.sqlite"
        self.s = Store(self.path)
        self.addCleanup(self.s.db.close)
        self.hub = Hub(self.s, FakeModel())
        self.now = 1700000000
        clock = patch.object(db, "utc", side_effect=lambda: self.now)
        clock.start()
        self.addCleanup(clock.stop)
        self.online()

    def online(self):
        for node in LABELS:
            self.s.hello(node, metrics(node), node)

    def submit(self, text, source="mac", **data):
        data.setdefault("nonce", uuid.uuid4().hex)
        with self.s.db:
            return self.s.submit(source, dict(text=text, **data))

    async def schedule(self):
        for row in self.s.pending():
            with self.s.db:
                self.s.start_plan(row)
            await self.hub.plan(row)
        with self.s.db:
            self.s.schedule()

    def take(self, node):
        with self.s.db:
            return self.s.poll(node, metrics(node)).get("job")

    def finish(self, node, job, result="ok", **kw):
        with self.s.db:
            return self.s.finish(node, proof(job, result=result, **kw))

    async def test_multi_device_and_no_raw_files_in_ui(self):
        info = self.submit("对比三台电脑的 CPU 负载与磁盘空间")
        await self.schedule()
        for n in LABELS:
            job = self.take(n)
            self.assertEqual(job["task"], info["id"])
            self.assertIsNone(self.take(n))
            self.finish(n, job, n + " result")
        for n in LABELS:
            state = self.s.state(n, {"thread": info["thread"]})
            self.assertEqual(state["self"], n)
            self.assertEqual(state["tasks"][0]["status"], "done")
            self.assertNotIn("lease", json.dumps(state))
            for x in LABELS:
                self.assertIn(x + " result", state["tasks"][0]["output"])
        self.hub.model.plan.assert_not_called()

    async def test_offline_target_never_moves_to_different_machine(self):
        self.s.nodes["windows"]["seen"] = 0
        tid = self.submit("检查 Windows 显卡")["id"]
        await self.schedule()
        self.assertEqual(self.s.task(tid)["status"], "waiting")
        for n in ("linux", "mac"):
            self.assertIsNone(self.take(n))
        self.online()
        await self.schedule()
        self.assertEqual(self.take("windows")["task"], tid)

    async def test_retry_rejects_stale_lease_and_deduplicates_results(self):
        tid = self.submit("运行 CPU 基准测试", target="remote")["id"]
        await self.schedule()
        original = self.take("linux")
        self.now += db.LEASE + 1
        self.online()
        await self.schedule()
        other = self.take("windows")
        with self.assertRaises(UserError):
            self.finish("linux", original, "stale")
        with self.assertRaises(UserError):
            self.finish("mac", other, "forged")
        self.finish("windows", other, "valid")
        self.finish("windows", other, "duplicate")
        self.assertEqual(self.s.task(tid)["output"], "valid")
        self.assertEqual(self.s.task(tid)["jobs"][0]["attempt"], 2)

    async def test_max_retries_and_heartbeat_limit(self):
        t = self.submit("检查本机内存")["id"]
        await self.schedule()
        for _ in range(db.MAX_ATTEMPTS):
            j = self.take("mac")
            for _ in range(4):
                self.now += 10
                self.s.poll("mac", {**metrics("mac"), **proof(j, active=True)})
            self.now += db.RUNTIME
            self.online()
            await self.schedule()
        self.assertEqual(self.s.task(t)["status"], "failed")

    async def test_queue_is_serial_within_thread_and_parallel_between_threads(self):
        one = self.submit("第一轮", target="windows")
        two = self.submit("第二轮", thread=one["thread"], source="linux", target="mac")
        separate = self.submit("另一会话", target="linux")
        await self.schedule()
        self.assertEqual(self.s.task(two["id"])["status"], "pending")
        self.assertEqual(self.take("linux")["task"], separate["id"])
        self.finish("windows", self.take("windows"), "前一轮的答案")
        await self.schedule()
        job = self.take("mac")
        messages = self.s.model_messages("mac", proof(job))
        self.assertEqual(messages[-2]["content"], "前一轮的答案")
        self.assertNotIn("另一会话", json.dumps(messages, ensure_ascii=False))

    async def test_memory_sync_edit_forget_and_prompt_scope(self):
        first = self.submit("记住：文档用中文", source="linux")
        await self.schedule()
        self.s.memory("mac", dict(text="文档用中文"))
        self.assertEqual(len(self.s.memories()), 1)
        mid = self.s.memories()[0]["id"]
        self.s.memory("windows", dict(id=mid, text="文档用英语"))
        self.submit("聊聊语法", thread=first["thread"], target="mac")
        await self.schedule()
        j = self.take("mac")
        messages = self.s.model_messages("mac", proof(j))
        self.assertIn("文档用英语", messages[0]["content"])
        self.assertNotIn("文档用中文", json.dumps(messages, ensure_ascii=False))
        self.s.forget(dict(id=mid))
        for n in LABELS:
            self.assertEqual(self.s.state(n, {})["memories"], [])
        self.assertNotIn("文档用英语", str(self.s.model_messages("mac", proof(j))))

    async def test_cancel_before_and_after_claim(self):
        one = self.submit("排队的请求")
        self.s.cancel("windows", one)
        two = self.submit("检查 Linux 的系统版本")
        await self.schedule()
        j = self.take("linux")
        await self.hub.dispatch("mac", "mac", "cancel", two)
        self.assertTrue(
            self.s.poll("linux", {**metrics("linux"), **proof(j, active=True)})[
                "cancel"
            ]
        )
        with self.assertRaises(UserError):
            self.finish("linux", j)
        for t in (one, two):
            self.assertEqual(self.s.task(t["id"])["status"], "cancelled")

    async def test_file_content_not_forwarded_to_model(self):
        raw = "name,amount\nprivate-fixture,42\n"
        t = self.submit(
            "分析附件", file={"name": "table.csv", "text": raw}, target="linux"
        )
        await self.schedule()
        j = self.take("linux")
        self.assertEqual(j["filetext"], raw)
        self.hub.model.plan.assert_not_called()
        self.assertNotIn("private-fixture", str(self.s.state("mac", {})))
        self.finish("linux", j, "private-fixture")
        self.submit("继续", thread=t["thread"], target="windows")
        await self.schedule()
        prompts = self.s.model_messages("windows", proof(self.take("windows")))
        self.assertNotIn("private-fixture", str(prompts))

    async def test_document_requires_digest_and_survives_restart(self):
        t = self.submit("请生成一份周报", target="windows")
        await self.schedule()
        job = self.take("windows")
        with self.assertRaises(UserError):
            self.finish("windows", job, "content", digest="invalid")
        digest = hashlib.sha256(b"content").hexdigest()
        self.finish("windows", job, "content", digest=digest)
        reopened = Store(self.path)
        self.addCleanup(reopened.db.close)
        self.assertEqual(reopened.artifact(job)["digest"], digest)
        self.assertEqual(reopened.task(t["id"])["status"], "done")

    async def test_authority_and_isolation(self):
        with self.assertRaises(UserError):
            self.s.hello("linux", metrics("mac"), "invalid")
        with self.assertRaises(UserError):
            await self.hub.dispatch("windows", "fake", "state", {})
        with self.assertRaises(UserError):
            await self.hub.dispatch("linux", "linux", "shell", {})
        with self.assertRaises(UserError):
            self.submit("password: " + ("x" * 15))
        with self.assertRaises(UserError):
            self.submit("查看", file={"name": "../data.csv", "text": "a"})
        with self.assertRaises(UserError):
            self.submit(
                "查看", file={"name": "data.csv", "text": "a" * (db.MAX_FILE + 1)}
            )
        with self.assertRaises(UserError):
            self.s.memory("linux", {"text": "x" * 401})
        with self.assertRaises(UserError):
            self.submit("路由", target="unknown")
        self.assertEqual(self.s.rows("SELECT id FROM tasks"), [])

    async def test_duplicate_submission_archive_and_state_version(self):
        t = self.submit("hi", nonce="repeat-010")
        self.assertEqual(t, self.submit("hi", nonce="repeat-010"))
        with self.assertRaises(UserError):
            self.s.archive(t)
        self.s.cancel("mac", t)
        self.s.archive(t)
        state = self.s.state("mac", {})
        self.assertEqual(state["threads"], [])
        self.assertNotIn("tasks", self.s.state("mac", {"version": state["version"]}))
        self.s.archive(dict(**t, archived=False))
        self.assertEqual(self.s.state("linux", {})["thread"], t["thread"])

    async def test_model_fallback_and_inference_idempotence(self):
        self.hub.model.plan.side_effect = ModelError("offline")
        t = self.submit("聊聊路由", target="mac")
        await self.schedule()
        self.assertEqual(self.s.task(t["id"])["planner"], "规则回退")
        j = self.take("mac")
        answers = await asyncio.gather(
            *(self.hub.infer("mac", proof(j)) for _ in range(3))
        )
        self.assertEqual(answers, [{"text": "test result"}] * 3)
        self.hub.model.complete.assert_awaited_once()

    async def test_restrict_gpu_and_separate_origins(self):
        t = self.submit("检查有 GPU 的电脑，告诉我显卡型号和显存", nonce="shared-010")
        other = self.submit("检查本机系统信息", source="linux", nonce="shared-010")
        self.assertNotEqual(t["id"], other["id"])
        await self.schedule()
        self.assertEqual(self.take("windows")["task"], t["id"])
        self.assertEqual(self.take("linux")["task"], other["id"])

    async def test_shared_inspection_waits_for_all_samples_and_routes_one_document(
        self,
    ):
        tid = self.submit(
            "请给三台电脑做一次硬件和性能巡检，汇总生成一份 Markdown 报告。"
        )["id"]
        await self.schedule()
        for i, node in enumerate(LABELS):
            j = self.take(node)
            self.assertEqual(j["action"], "report")
            self.assertNotIn("samples", j)
            raw = json.dumps(
                dict(
                    System=node,
                    GPU="",
                    Cores=8,
                    Load=15,
                    RamMB=8192,
                    FreeGB=12,
                    Micros=17000,
                    Primes=348513,
                )
            )
            self.finish(node, j, raw)
            self.assertEqual(len(self.s.task(tid)["jobs"]), 3 if i < 2 else 4)
        await self.schedule()
        worker = self.s.task(tid)["jobs"][-1]["worker"]
        merge = self.take(worker)
        self.assertEqual(len(merge["samples"]), 3)
        self.finish(
            worker, merge, "checked", digest=hashlib.sha256(b"checked").hexdigest()
        )
        self.assertEqual(self.s.task(tid)["output"], "checked")
        self.hub.model.plan.assert_not_called()

    async def test_bad_inspection_not_published(self):
        tid = self.submit("/report", target="linux")["id"]
        await self.schedule()
        self.finish("linux", self.take("linux"), "{}")
        self.assertEqual(self.s.task(tid)["status"], "failed")
        self.assertEqual(len(self.s.task(tid)["jobs"]), 1)

    async def test_mentioning_platforms_does_not_repeat_inference(self):
        tid = self.submit("解释一下 Mac、Windows 和 Linux 的区别")["id"]
        await self.schedule()
        self.assertEqual(self.s.task(tid)["target"], "auto")
        self.assertEqual(len(self.s.task(tid)["jobs"]), 1)

    async def test_conflict_detection_and_rename(self):
        a = self.s.memory("mac", {"text": "first"})
        self.s.memory("linux", dict(**a, expected="first", text="second"))
        with self.assertRaises(UserError):
            self.s.memory("windows", dict(**a, expected="first", text="third"))
        with self.assertRaises(UserError):
            self.s.forget(dict(**a, expected="first"))
        self.assertEqual(self.s.memories()[0]["text"], "second")
        t = self.submit("hello")
        await self.hub.dispatch(
            "mac", "mac", "rename", dict(**t, title="My title", expected="hello")
        )
        self.assertEqual(self.s.state("windows", {})["threads"][0]["title"], "My title")
        with self.assertRaises(UserError):
            self.s.rename(dict(**t, title="stale", expected="hello"))
        with self.assertRaises(UserError):
            self.submit("记住：密码是" + "x" * 8)
        with self.assertRaises(UserError):
            self.submit("content\x1b[2J")

    async def test_lease_renewal_does_not_invalidate_chat(self):
        t = self.submit("检查本机磁盘")
        await self.schedule()
        j = self.take("mac")
        v = self.s.version()
        self.s.poll("mac", {**metrics("mac"), **proof(j, active=True)})
        self.assertEqual(v, self.s.version())
        self.finish("mac", j)
        self.assertNotEqual(v, self.s.version())
        self.assertEqual(self.s.task(t["id"])["status"], "done")

    async def test_thread_note_sync_scope_conflict_and_removal(self):
        one = self.submit("续写文档", target="mac")
        two = self.submit("独立任务", target="linux")
        val = "only this thread"
        req = dict(thread=one["thread"], text=val, revision=0)
        await self.hub.dispatch("windows", "windows", "note", req)
        for device in LABELS:
            self.assertEqual(self.s.state(device, one)["note"]["text"], val)
            self.assertNotIn(val, str(self.s.state(device, two)))
        with self.assertRaises(UserError):
            await self.hub.dispatch("mac", "mac", "note", req)
        with self.assertRaises(UserError):
            await self.hub.dispatch(
                "mac",
                "mac",
                "note",
                dict(req, text="password: " + "x" * 12, revision=1),
            )
        await self.schedule()
        a, b = self.take("mac"), self.take("linux")
        self.assertIn(val, str(self.s.model_messages("mac", a)))
        self.assertNotIn(val, str(self.s.model_messages("linux", b)))
        await self.hub.dispatch(
            "linux", "linux", "note", dict(req, text="", revision=1)
        )
        self.assertNotIn(val, str(self.s.model_messages("mac", a)))
        self.assertEqual(self.s.note(one["thread"])["revision"], 2)
        self.assertEqual(self.s.memories(), [])

    def test_intent_patterns(self):
        self.assertEqual(simple_action("比较三台电脑的系统版本", False), "system")
        self.assertEqual(scope("另一台机器", "auto", "linux"), "remote")
        self.assertEqual(scope("Windows 和 Linux 对比", "auto", "mac"), "linux,windows")
        self.assertEqual(scope("检查 Mac", "linux", "windows"), "linux")
        self.assertEqual(simple_action("SHA-256 校验", True), "hash")
        self.assertIsNone(simple_action("请解释 CPU 是什么", False))
        self.assertEqual(simple_action("记住：苹果", False), "remember")
        self.assertEqual(simple_action("列出共享记忆", False), "recall")


if __name__ == "__main__":
    unittest.main()

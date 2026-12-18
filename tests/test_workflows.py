import json
import sys
import tempfile
import unittest
import uuid
from pathlib import Path
from unittest.mock import AsyncMock

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
from db import Store, UserError
from model import ModelError
from plans import TOOLS
from routing import LABELS, SYSTEMS
from server import Hub
from workflows import digest, fixture

PROMPT = "Linux 统计附件，Windows 计算哈希，Mac 保存报告"
BODY = "项目,数量\n测试甲,2\n测试乙,4\n"


class WorkflowTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name) / "test.sqlite3"
        self.ai = AsyncMock()
        self.ai.name = "fixture"
        self.start()

    def start(self):
        self.s = Store(self.path)
        self.addCleanup(self.s.db.close)
        self.hub = Hub(self.s, self.ai)
        for n in LABELS:
            self.register(n)

    def register(self, n):
        self.s.hello(
            n,
            dict(os=SYSTEMS[n], workflow=1, protocol=1, tools=list(TOOLS), cores=8),
            n,
        )

    async def submit(self, text=PROMPT, attach=True, **kwargs):
        data = dict(text=text, nonce=uuid.uuid4().hex, **kwargs)
        if attach:
            data["file"] = {"name": "demo.csv", "text": BODY}
        t = await self.hub.dispatch("mac", "mac", "submit", data)
        for row in self.s.pending():
            with self.s.db:
                self.s.start_plan(row)
            await self.hub.plan(row)
        return t["id"]

    async def op(self, tid, name, node="mac"):
        return await self.hub.dispatch(node, node, name, {"id": tid})

    def take(self, n):
        with self.s.db:
            self.s.schedule()
            return self.s.poll(n, dict(cores=8)).get("job")

    def finish(self, n, j, result=None, **kw):
        payload = {
            "id": j["id"],
            "lease": j["lease"],
            "input_digest": j.get("input_digest"),
        }
        if result is not None:
            payload["result"] = result
        payload.update(kw)
        with self.s.db:
            return self.s.finish(n, payload)

    def inputs(self):
        left = self.take("linux")
        right = self.take("windows")
        self.assertEqual(left["action"], "analyze")
        self.assertEqual(right["action"], "hash")
        self.assertIsNone(self.take("mac"))
        self.assertEqual(left["input_digest"], digest(BODY))
        self.assertEqual(left["text"], "附件统计")
        return left, right

    def stats(self, j):
        self.finish("linux", j, "| 字段 | 非空 | 空值 | 合计 |\n| 数量 | 2 | 0 | 6 |")

    def sha(self, j):
        return self.finish("windows", j, digest(BODY))

    async def test_parallel_inputs_and_content_checked_delivery(self):
        t = await self.submit()
        a, b = self.inputs()
        self.stats(a)
        self.assertIsNone(self.take("mac"))
        self.sha(b)
        p = self.take("mac")
        self.assertEqual(p["action"], "publish")
        self.assertIn("数量", p["filetext"])
        self.assertIn(digest(BODY), p["filetext"])
        self.assertNotIn("测试甲", p["filetext"])
        self.finish("mac", p, p["filetext"], digest=p["input_digest"])
        task = self.s.task(t)
        self.assertEqual(task["status"], "done")
        self.assertEqual(task["jobs"][2]["depends"], [1, 2])
        self.assertNotIn("测试甲", str(task))
        self.assertEqual(self.s.artifact(p)["digest"], digest(task["output"]))
        evidence = await self.op(a["id"], "evidence", "windows")
        self.assertIn("数量", evidence["result"])
        self.assertNotIn("测试甲", str(evidence))
        self.assertNotIn("lease", evidence)
        self.ai.plan.assert_not_called()
        self.ai.decompose.assert_not_called()
        self.assertEqual(task["usage"]["requests"], 0)

    async def test_pause_across_restart_resume_and_lease_isolation(self):
        t = await self.submit()
        a = self.take("linux")
        await self.op(t, "pause", "windows")
        self.stats(a)
        self.assertFalse(
            self.s.one("SELECT tried FROM jobs WHERE task=? AND status='waiting'", t)[
                "tried"
            ]
        )
        self.assertEqual(self.s.task(t)["status"], "paused")
        self.assertIsNone(self.take("windows"))
        self.s.db.close()
        self.start()
        self.assertIsNone(self.take("windows"))
        await self.op(t, "resume", "linux")
        self.assertIsNone(self.take("linux"))
        self.sha(self.take("windows"))
        self.assertEqual(self.take("mac")["action"], "publish")
        self.assertEqual(self.s.task(t)["jobs"][0]["attempt"], 1)

    async def test_failed_input_guards_downstream_retry_reuses_completed_branch(self):
        t = await self.submit()
        a, b = self.inputs()
        self.stats(a)
        self.finish("windows", b, "wrong hash")
        self.assertIsNone(self.take("mac"))
        self.assertEqual(self.s.task(t)["status"], "failed")
        await self.op(t, "retry", "windows")
        self.assertIsNone(self.take("linux"))
        new = self.take("windows")
        self.assertNotEqual(new["lease"], b["lease"])
        with self.assertRaises(UserError):
            self.sha(b)
        self.sha(new)
        p = self.take("mac")
        self.finish("mac", p, p["filetext"], digest=p["input_digest"])
        self.assertEqual([j["attempt"] for j in self.s.task(t)["jobs"]], [1, 2, 1])
        with self.assertRaises(UserError):
            await self.op(t, "retry")

    async def test_verify_is_on_a_different_worker_and_blocks_artifacts_until_it_passes(
        self,
    ):
        t = await self.submit(PROMPT + "，复核报告")
        a, b = self.inputs()
        self.stats(a)
        self.sha(b)
        p = self.take("mac")
        self.finish("mac", p, p["filetext"], digest=p["input_digest"])
        self.assertIsNone(self.take("mac"))
        self.assertEqual(self.s.task(t)["jobs"][2]["artifact"], "")
        with self.assertRaises(UserError):
            self.s.artifact(p)
        n = self.s.task(t)["jobs"][3]["worker"]
        check = self.take(n)
        self.assertEqual(check["action"], "verify")
        self.finish(n, check, "tampered")
        self.assertEqual(self.s.task(t)["status"], "failed")
        await self.op(t, "retry")
        with self.s.db:
            self.s.schedule()
        n = self.s.task(t)["jobs"][3]["worker"]
        check = self.take(n)
        self.finish(n, check, digest(check["filetext"]))
        self.assertEqual(self.s.task(t)["status"], "done")
        self.assertEqual(self.s.artifact(p)["digest"], p["input_digest"])

    async def test_altered_report_fails_even_if_digest_matches_altered_content(self):
        t = await self.submit()
        a, b = self.inputs()
        self.stats(a)
        self.sha(b)
        p = self.take("mac")
        self.finish("mac", p, "changed", digest=digest("changed"))
        self.assertEqual(self.s.task(t)["status"], "failed")
        with self.assertRaises(UserError):
            self.s.artifact(p)

    async def test_approval_and_control_are_session_bound(self):
        t = await self.submit("/plan " + PROMPT)
        self.assertEqual(self.s.task(t)["status"], "review")
        for node in LABELS:
            self.assertIsNone(self.take(node))
        self.ai.decompose.assert_not_called()
        with self.assertRaises(UserError):
            await self.hub.dispatch("linux", "stale", "resume", {"id": t})
        await self.op(t, "resume", "windows")
        a, b = self.inputs()
        await self.op(t, "cancel")
        with self.assertRaises(UserError):
            self.stats(a)
        with self.assertRaises(UserError):
            self.sha(b)
        with self.assertRaises(UserError):
            await self.op(t, "retry")
        self.assertEqual(self.s.task(t)["status"], "cancelled")

    async def test_model_plan_is_bounded_and_needs_approval(self):
        self.ai.decompose.return_value = {
            "steps": [
                {"tool": "system", "target": "linux"},
                {"tool": "benchmark", "target": "windows", "depends": [1]},
            ]
        }
        tid = await self.submit("/plan 先读 Linux 状态再用 Windows 进行运算", False)
        self.assertEqual(self.s.task(tid)["planner"], "DeepSeek 规划")
        for node in LABELS:
            self.assertIsNone(self.take(node))
        await self.op(tid, "resume")
        self.assertIsNone(self.take("windows"))
        self.finish("linux", self.take("linux"), "CPU 内存 可用空间")
        self.assertEqual(self.take("windows")["action"], "benchmark")
        self.ai.decompose.return_value = {"steps": [{"tool": "shell"}]}
        bad = await self.submit("/plan 未支持的工具", False)
        self.assertEqual(self.s.task(bad)["status"], "failed")
        self.assertFalse(self.s.task(bad)["jobs"])

    async def test_no_model_fallback_loses_constraints(self):
        self.ai.decompose.side_effect = ModelError("not available")
        tid = await self.submit(
            "/plan Windows 检查 GPU，Linux 跑分，Mac 汇总报告", False
        )
        task = self.s.task(tid)
        self.assertEqual(task["planner"], "本地规划回退")
        self.assertEqual(task["status"], "review")
        self.assertEqual(
            [j["required"] for j in task["jobs"]], ["windows", "linux", "mac"]
        )

    async def test_selftest_is_actually_graded(self):
        t = await self.submit("/selftest", False)
        for n in LABELS:
            j = self.take(n)
            self.assertEqual(j["action"], "selftest")
            raw, total = fixture(j["task"], j["id"])
            analysis = f"| 数量 | 3 | 0 | {total} |"
            value = {
                "analysis": analysis,
                "source": digest(raw),
                "primes": 9592,
                "file": digest(analysis),
            }
            if n == "windows":
                value["file"] = "broken"
            self.finish(n, j, json.dumps(value))
        self.assertEqual(self.s.task(t)["status"], "failed")
        self.assertIn("回归自测未通过", self.s.task(t)["output"])

    async def test_exclusions_do_not_create_unrequested_side_effects(self):
        t = await self.submit("仅计算 SHA256，不要保存文件")
        self.assertEqual(self.s.task(t)["action"], "hash")
        other = await self.submit("请分析附件，不用校验，也别写报告")
        self.assertEqual(self.s.task(other)["action"], "analyze")
        no = await self.submit("请计算校验值，不要校验")
        self.assertEqual(self.s.task(no)["status"], "failed")
        self.assertEqual(self.s.task(no)["jobs"], [])
        ambiguous = await self.submit("不要在 Windows 运行，统计附件")
        self.assertEqual(self.s.task(ambiguous)["status"], "failed")
        self.assertEqual(self.s.task(ambiguous)["jobs"], [])
        self.ai.complete.assert_not_called()

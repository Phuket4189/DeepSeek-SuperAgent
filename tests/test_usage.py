import asyncio
import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
import usage
from db import Store
from model import Model, ModelError
from routing import direct_chat
from server import Hub


class MeterTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        self.s = Store(":memory:")
        self.addCleanup(self.s.db.close)
        self.model = Model.__new__(Model)
        self.model.name = "fixture"
        self.model.limit = asyncio.Semaphore(2)

    def ticket(self, s):
        with self.s.db:
            return self.s.submit("mac", {"text": s, "nonce": "sample00" + s})["id"]

    def test_rules(self):
        for line in (
            "你好",
            "请解释二分法",
            "把它翻译成英文",
            "translate this",
            "刚才说了什么",
        ):
            self.assertTrue(direct_chat(line), line)
        self.assertFalse(direct_chat("解释一下并保存文档"))
        self.assertEqual(
            usage.tokens({"prompt_tokens": 4, "completion_tokens": 2}), (4, 2, 6)
        )
        self.assertEqual(
            usage.tokens(
                {"prompt_tokens": True, "completion_tokens": -4, "total_tokens": "2"}
            ),
            (None, None, None),
        )

    async def test_ledger_separates_plan_and_generation_per_task(self):
        a = self.ticket("a")
        b = self.ticket("b")
        self.model._call = lambda messages, structured: (
            "done",
            None if messages == "b" else {"total_tokens": 8},
        )
        await asyncio.gather(
            usage.attributed(self.s.db, a, "plan", self.model.complete("a", True)),
            usage.attributed(self.s.db, b, "answer", self.model.complete("b")),
            usage.attributed(self.s.db, a, "answer", self.model.complete("a")),
        )
        self.assertEqual(self.s.task(a)["usage"]["tokens"], 16)
        self.assertEqual(self.s.task(a)["usage"]["requests"], 2)
        self.assertIsNone(self.s.task(b)["usage"]["tokens"])
        self.assertEqual(self.s.task(b)["usage"]["requests"], 1)
        c = self.ticket("c")
        self.assertEqual(self.s.task(c)["usage"]["tokens"], 0)
        self.s.db.execute("DELETE FROM metered_tasks WHERE task=?", (c,))
        self.assertIsNone(self.s.task(c)["usage"])

    async def test_count_failed_and_interrupted_calls(self):
        a = self.ticket("x")

        def fail(*args):
            raise ModelError("too long", {"total_tokens": 18})

        self.model._call = fail
        with self.assertRaises(ModelError):
            await usage.attributed(self.s.db, a, "answer", self.model.complete([]))
        report = self.s.task(a)["usage"]
        self.assertEqual(report["tokens"], 18)
        self.assertEqual(report["calls"][0]["status"], "error")

    async def test_direct_chat_skips_plan(self):
        for ask in ["你好", "请翻译问候语"]:
            tid = self.ticket(ask)
            pending = self.s.pending()[0]
            self.s.start_plan(pending)
            await Hub(self.s, self.model).plan(pending)
            row = self.s.task(tid)
            self.assertEqual(row["action"], "chat")
            self.assertEqual(row["usage"]["requests"], 0)

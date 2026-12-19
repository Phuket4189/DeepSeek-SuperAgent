import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
import attention
from db import Store, UserError
from probes import Target, result


class InboxTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name) / "events.sqlite"
        self.t = Target(
            "orders",
            "订单查询",
            "http",
            port=8123,
            path="/total",
            field="total",
            expected=46,
        )
        self.start()
        self.now = 1700000000

    def start(self):
        self.s = Store(self.path)
        self.addCleanup(self.s.db.close)
        attention.configure(self.s, [self.t])

    def push(self, ok):
        self.now += 30
        with self.s.db:
            return attention.sample(
                self.s,
                self.t,
                result(
                    ok,
                    "wrong_value"
                    if ok is False
                    else "ok"
                    if ok is True
                    else "sensor_error",
                ),
                self.now,
            )

    def task(self):
        self.assertIsNone(self.push(False))
        tid = self.push(False)
        self.assertIsNotNone(tid)
        return tid

    def decide(self, tid, op="accept", revision=None):
        with self.s.db:
            return attention.review(
                self.s,
                "linux",
                dict(
                    id=tid,
                    decision=op,
                    revision=revision or attention.header(self.s, tid)["revision"],
                ),
            )

    def mode(self, value):
        version = self.s.one("SELECT revision FROM sensors")["revision"]
        with self.s.db:
            return attention.mode(
                self.s, dict(source=self.t.id, mode=value, revision=version)
            )

    def test_threshold_dedup_recovery_rearm_and_unknown(self):
        self.push(False)
        self.push(True)
        tid = self.task()
        self.push(False)
        self.push(False)
        self.assertEqual(attention.header(self.s, tid)["hits"], 4)
        self.assertEqual(attention.summary(self.s)["pending"], 1)
        self.assertFalse(self.s.pending())
        self.push(True)
        self.push(None)
        self.push(True)
        self.assertEqual(attention.header(self.s, tid)["resolved"], 0)
        self.push(True)
        self.assertEqual(attention.header(self.s, tid)["resolved"], self.now)
        self.assertEqual(attention.summary(self.s)["pending"], 1)
        other = self.task()
        self.assertNotEqual(other, tid)
        self.assertEqual(attention.summary(self.s)["pending"], 2)

    def test_restart_during_investigation_and_stale_concurrent_review(self):
        tid = self.task()
        with self.s.db:
            first = attention.claim(self.s, self.now)
        self.s.db.close()
        self.start()
        self.assertIsNone(self.push(False))
        with self.s.db:
            claimed = attention.claim(self.s, self.now)
            self.assertIsNotNone(claimed)
            self.assertFalse(attention.deliver(self.s, first, "old", {}))
            self.assertTrue(attention.deliver(self.s, claimed, "confirmed report", {}))
        t = self.s.task(tid)
        self.assertEqual(t["status"], "attention")
        self.assertEqual(t["jobs"], [])
        revision = t["observation"]["revision"]
        self.push(True)
        self.push(True)
        with self.assertRaises(UserError):
            self.decide(tid, revision=revision)
        self.assertEqual(self.decide(tid)["status"], "accepted")
        j = self.s.task(tid)["jobs"][0]
        self.assertEqual(self.s.artifact(j)["text"], "confirmed report")
        with self.assertRaises(UserError):
            self.decide(tid)
        self.assertEqual(
            attention.inbox(self.s, True)["cases"][0]["reviewed_by"], "linux"
        )
        self.assertEqual(attention.summary(self.s)["pending"], 0)
        self.assertFalse(self.s.memories())

    def test_paused_source_manual_start_stop_and_no_late_result(self):
        self.mode("off")
        self.push(False)
        self.push(False)
        self.assertEqual(attention.summary(self.s)["pending"], 0)
        self.mode("observe")
        tid = self.task()
        self.assertIsNone(attention.claim(self.s, self.now))
        with self.assertRaises(UserError):
            self.decide(tid)
        self.decide(tid, "prepare")
        with self.s.db:
            job = attention.claim(self.s, self.now)
        self.mode("off")
        self.assertFalse(attention.deliver(self.s, job, "no", {}))
        self.assertEqual(self.s.task(tid)["status"], "noticed")
        self.decide(tid, "dismiss")
        self.assertFalse(attention.deliver(self.s, job, "no", {}))
        self.assertEqual(self.s.task(tid)["status"], "cancelled")
        self.assertEqual(self.s.task(tid)["jobs"], [])

    def test_ack_active_episode_does_not_create_repeat_alerts(self):
        tid = self.task()
        with self.s.db:
            self.s.cancel("mac", dict(id=tid))
        self.assertIsNone(self.push(False))
        self.assertEqual(len(attention.inbox(self.s, True)["cases"]), 1)
        self.assertFalse(self.s.pending())
        self.assertEqual(self.s.task(tid)["status"], "cancelled")

    def test_undecided_event_cannot_become_a_chat_or_run_a_tool(self):
        tid = self.task()
        t = self.s.task(tid)
        with self.assertRaises(UserError):
            with self.s.db:
                self.s.submit(
                    "mac", dict(text="continue", nonce="12345678", thread=t["thread"])
                )
        self.assertEqual(t["action"], "watch")
        self.assertFalse(self.s.pending())
        self.assertNotIn("unique_key", str(t))
        self.assertNotIn("127.0.0.1", str(attention.inbox(self.s)))

    def test_background_work_cannot_hijack_default_conversation(self):
        task = self.task()
        self.assertEqual(self.s.state("mac", {})["thread"], "new")
        regular = self.s.submit("mac", dict(nonce="personal-thread", text="你好"))
        self.assertEqual(self.s.state("windows", {})["thread"], regular["thread"])
        explicit = self.s.state("linux", {"thread": self.s.task(task)["thread"]})
        self.assertEqual(explicit["tasks"][0]["status"], "preparing")

    def test_service_instances_and_restart_bursts(self):
        target = Target("live", "api", "service", unit="demo.service")

        def note(cycle, now, counts=0):
            sample = result(True, "ok", release=cycle, restarts=counts)
            with self.s.db:
                previous = attention.track_start(self.s, target, sample, now)
            return previous, sample

        self.assertEqual(note("a", 100)[0], None)
        self.assertEqual(note("b", 101)[0], "a")
        self.assertEqual(note("b", 102)[1]["recent_restarts"], 1)
        self.assertEqual(note("c", 103)[1]["recent_restarts"], 2)
        self.assertEqual(note("d", 104)[1]["code"], "restart_loop")
        self.assertEqual(note("d", 405)[1]["code"], "ok")
        self.assertEqual(note("e", 410, 4)[1]["recent_restarts"], 4)

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
from db import Store
from reliability import HALF_LIFE, LIFETIME, WINDOW, adjustment, record
from routing import rank


class ReliabilityTest(unittest.TestCase):
    def setUp(self):
        self.s = Store(":memory:")
        self.addCleanup(self.s.db.close)
        tid = self.s.submit("mac", {"nonce": "reliability-test", "text": "检查设备"})[
            "id"
        ]
        self.s.db.execute("UPDATE tasks SET action='system' WHERE id=?", (tid,))
        self.s.db.execute(
            "INSERT INTO jobs(task,required,worker,status) VALUES(?,'auto','windows','running')",
            (tid,),
        )
        self.job = self.s.one("SELECT * FROM jobs")
        self.nodes = {
            k: dict(
                online=True,
                cores=8,
                load=1,
                tools=["system"],
                gpu="g" if k == "windows" else "",
            )
            for k in ("mac", "linux", "windows")
        }
        self.now = 10000000

    def choose(self, required="auto", busy=None):
        return rank(
            dict(action="system", source="mac", prefer="auto"),
            required,
            self.nodes,
            busy or set(),
            None,
            [],
            self.now,
            adjustment(self.s, "system", self.now),
        )

    def test_soft_recent_history_never_overrides_filters(self):
        self.nodes["linux"]["load"] = 3
        self.assertEqual(self.choose()[0][1], "windows")
        for _ in range(2):
            record(self.s, self.job, self.now, True)
        self.assertEqual(self.choose()[0][1], "windows")
        record(self.s, self.job, self.now, False)
        self.assertEqual(self.choose()[0][1], "linux")
        self.assertIn("超时", self.choose()[1][2])
        self.assertEqual(self.choose("gpu")[0][1], "windows")
        self.assertEqual(self.choose("windows")[0][1], "windows")
        self.assertEqual(self.choose("windows", {"windows"}), [])
        self.nodes["windows"]["online"] = False
        self.assertEqual(self.choose("gpu"), [])

    def test_decay_cap_expiry_and_isolation(self):
        for _ in range(40):
            record(self.s, self.job, self.now, True)
        at = lambda n: adjustment(self.s, "system", self.now + n)
        self.assertEqual(at(0)["windows"]["penalty"], 18)
        self.assertEqual(at(0)["windows"]["count"], WINDOW)
        self.assertLess(at(HALF_LIFE * 4)["windows"]["penalty"], 18)
        self.assertEqual(at(LIFETIME + 1), {})
        self.assertEqual(adjustment(self.s, "benchmark", self.now), {})
        for _ in range(WINDOW):
            record(self.s, self.job, self.now + 1, False)
        self.assertEqual(at(1)["windows"]["penalty"], 0)

import dataclasses
import json
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
import diagnostics
import probes
import shape
from db import Store


class ShapeTests(unittest.TestCase):
    def setUp(self):
        d = tempfile.TemporaryDirectory()
        self.addCleanup(d.cleanup)
        self.path = Path(d.name) / "baseline.db"
        self.s = Store(self.path)
        self.addCleanup(self.s.db.close)
        self.t = probes.Target(
            "schema",
            "Schema",
            "http",
            port=8000,
            path="/health",
            field="status",
            expected="ok",
            track_shape=True,
        )

    def feed(self, data, learn=True, target=None):
        t = target or self.t
        reading = probes.inspect_json(
            json.dumps(dict(status="ok", data=data)).encode(), t
        )
        with self.s.db:
            return shape.compare(self.s, t, reading, learn)

    def test_changes_are_detected_without_predetermined_field_names(self):
        for i in range(3):
            obj = {"unknown-header": 22 + i, "line_count": 3, "other": [2, 4, 5]}
            if i == 0:
                obj["temporary"] = True
            r = self.feed(obj)
            self.assertTrue(r["ok"])
            self.assertNotIn("_shape", r)
        self.assertEqual(r["stable_fields"], 5)
        self.assertTrue(
            self.feed(
                {"unknown-header": 1.5, "line_count": 30, "other": [], "new": 42}
            )["ok"]
        )
        self.s.db.close()
        self.s = Store(self.path)
        self.addCleanup(self.s.db.close)
        broken = self.feed({"line_count": "3", "other": []})
        self.assertEqual(
            (broken["ok"], broken["code"], broken["missing"], broken["changed"]),
            (False, "schema", 1, 1),
        )
        for _ in range(5):
            self.assertFalse(self.feed({"line_count": "3", "other": []})["ok"])
        self.assertTrue(
            self.feed({"unknown-header": 2, "line_count": 1, "other": ["different"]})[
                "ok"
            ]
        )
        record = self.s.one("SELECT * FROM response_shapes")
        self.assertNotIn("unknown-header", str(record))
        model = diagnostics.packet(
            dict(kind="http", initial=broken, repeat=broken, related=[])
        )
        self.assertEqual(model["initial"]["missing"], 1)
        self.assertNotIn("unknown-header", str(model))
        self.assertNotIn("fields=", str(model))
        self.assertEqual(
            self.feed({}, target=dataclasses.replace(self.t, shape_epoch=2))[
                "baseline_samples"
            ],
            1,
        )

    def test_ad_hoc_reads_cannot_change_reference(self):
        for _ in range(5):
            self.assertEqual(
                self.feed({"value": 13}, learn=False)["baseline_samples"], 0
            )
        self.assertIsNone(self.s.one("SELECT * FROM response_shapes"))
        for _ in range(3):
            self.feed({"value": 13})
        self.assertEqual(self.feed({}, learn=False)["code"], "schema")
        self.assertEqual(self.feed({"value": False})["changed"], 1)
        self.assertEqual(
            self.feed({"value": 13}, target=dataclasses.replace(self.t, path="/other"))[
                "baseline_samples"
            ],
            1,
        )

    def test_over_limit_reports_unavailable_never_healthy(self):
        reading = self.feed({str(i): i for i in range(180)})
        self.assertIsNone(reading["ok"])
        self.assertEqual(reading["code"], "shape_unavailable")
        self.assertFalse(self.s.one("SELECT * FROM response_shapes"))

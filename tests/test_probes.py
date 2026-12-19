import collections
import json
import sys
import tempfile
import threading
import time
import unittest
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
import logbridge
import probes


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        code = 302 if self.path == "/jump" else (503 if self.path == "/failed" else 200)
        self.send_response(code)
        if code == 302:
            self.send_header("Location", "http://127.0.0.1:1/should-never-follow")
        self.end_headers()
        data = {
            "/good": b'{"data":{"n":46}}',
            "/bad": b'{"data":{"n":36}}',
            "/secret": b'{"data":{"n":"private-text-here"}}',
            "/missing": b"{}",
            "/huge": b" " * 65537,
        }
        self.wfile.write(data.get(self.path, b"not json"))

    def log_message(self, *_):
        pass


class ProbeTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.http = ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=cls.http.serve_forever, daemon=True).start()

    @classmethod
    def tearDownClass(cls):
        cls.http.shutdown()
        cls.http.server_close()

    def test_real_loopback_semantic_checks_and_no_redirects(self):
        for path, kind in (
            ("/good", "ok"),
            ("/bad", "wrong_value"),
            ("/secret", "wrong_value"),
            ("/missing", "missing_field"),
            ("/jump", "http_status"),
            ("/failed", "http_status"),
            ("/text", "invalid_json"),
            ("/huge", "response_too_large"),
        ):
            with self.subTest(path=path):
                t = probes.Target(
                    "test",
                    "测试接口",
                    "http",
                    port=self.http.server_port,
                    path=path,
                    field="data.n",
                    expected=46,
                )
                observation = probes.read(t, {})
                self.assertEqual(observation["code"], kind)
                self.assertNotIn("private-text", str(observation))
                self.assertEqual(observation["ok"], path == "/good")
                if path == "/bad":
                    self.assertEqual(
                        (observation["status"], observation["actual"]), (200, 36)
                    )
                if path == "/jump":
                    self.assertEqual(observation["status"], 302)

    def test_configuration_is_bounded(self):
        for kwargs in [
            dict(kind="http", port=1, path="//example.org"),
            dict(kind="http", port=1, path="/health?token=x"),
            dict(kind="http", port=5, path="/ready", field="n", expected="secret"),
            dict(kind="service", unit="bad;exit.service"),
            dict(kind="terminal", node="outside", cpu_max=90),
            dict(kind="disk", free_min=1, interval=1),
            dict(kind="disk", free_min=1, failures=0),
        ]:
            with self.assertRaises(ValueError):
                probes.Target("test", "test", **kwargs)
        with tempfile.TemporaryDirectory() as d:
            f = Path(d) / "test.json"
            item = dict(id="test", kind="disk", free_min=3, label="test")
            f.write_text(json.dumps(dict(targets=[item, item])))
            with self.assertRaises(ValueError):
                probes.load_targets(f)

    def test_no_false_recovery_on_missing_device_or_broken_sampler(self):
        target = probes.Target(
            "mac-res", "Mac", "terminal", node="mac", cpu_max=92, free_min=3
        )
        self.assertIsNone(probes.read(target, {})["ok"])
        self.assertEqual(
            probes.read(target, {"mac": dict(online=True, load=98, free_gb=4)})["code"],
            "cpu_high",
        )
        self.assertEqual(
            probes.read(target, {"mac": dict(online=True, load=18, free_gb=2)})["code"],
            "disk_low",
        )
        with patch("probes.subprocess.run", side_effect=OSError()):
            self.assertIsNone(
                probes.service(
                    probes.Target("test", "service", "service", unit="web.service")
                )["ok"]
            )

    def test_log_rollup_only_counts_errors_and_expires(self):
        self.assertIsNone(logbridge.classify(b'GET /not-found HTTP/1.1" 404'))
        error = logbridge.classify(
            b'GET /data?private-value=1 HTTP/1.1" 500 Internal Server Error'
        )
        self.assertEqual(error, "http5xx")
        ring = collections.deque([(100, error), (101, "oom")])
        snap = logbridge.snapshot(ring, 210)
        self.assertEqual(snap["http5xx"], 1)
        self.assertNotIn("private", str(snap))
        self.assertEqual(logbridge.snapshot(ring, 222)["oom"], 0)
        with tempfile.TemporaryDirectory() as d:
            target = probes.Target("test", "test", "journal", unit="test.service")
            dest = Path(d) / "superagent-signals-test"
            dest.mkdir()
            f = dest / "counts.json"
            f.write_text(json.dumps(snap))
            self.assertIsNone(probes.journal(target, Path(d))["ok"])
            snap.update(ts=int(time.time()))
            f.write_text(json.dumps(snap))
            self.assertFalse(probes.journal(target, Path(d))["ok"])

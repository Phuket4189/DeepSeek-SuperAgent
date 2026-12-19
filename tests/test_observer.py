import json
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import AsyncMock

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
import attention
import diagnostics
import probes
from db import Store, UserError
from model import ModelError
from observer import Observer
from server import Hub


class AutonomousTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.s = Store(Path(tmp.name) / "autonomy.sqlite")
        self.addCleanup(self.s.db.close)
        self.model = AsyncMock()
        self.model.name = "fake"
        self.hub = Hub(self.s, self.model)
        self.http = probes.Target(
            "receipt",
            "演示服务",
            "http",
            port=7123,
            path="/private-test-name",
            field="total",
            expected=46,
            group="service",
            exercise=True,
            fixture="receipt-v1",
        )
        self.disk = probes.Target(
            "disk", "关联设备", "disk", free_min=1, group="service"
        )
        self.watch = Observer(self.hub, [self.http, self.disk], True, 2)
        self.hub.observer = self.watch
        self.bad = probes.result(
            False, "wrong_value", status=200, expected=46, actual=36, field="total"
        )
        self.good = probes.result(True, "ok", status=200, actual=46, field="total")
        self.reply = json.dumps(
            dict(
                hypothesis="最后一行未计入",
                check="与全量记录对照",
                test="总额应为46",
                candidate="sum_all",
            )
        )

    async def fire(self):
        await self.watch.sample(self.http)
        await self.watch.sample(self.http)
        with self.s.db:
            claimed = attention.claim(self.s, 101)
        self.assertTrue(claimed)
        return claimed

    async def test_no_user_prompt_or_device_is_needed_for_loop(self):
        self.watch.read = AsyncMock(return_value=self.bad)
        self.model.complete.side_effect = ['{"tool":"repeat"}', self.reply]
        c = await self.fire()
        await self.watch.prepare(c)
        t = self.s.task(c["task"])
        self.assertEqual(t["status"], "attention")
        self.assertEqual(t["source"], "observer")
        self.assertEqual(t["observation"]["policy"], "model")
        self.assertIn("HTTP 状态 200", t["output"])
        self.assertIn("5/5", t["output"])
        self.assertIn("sum(rows)", t["output"])
        self.assertEqual(self.model.complete.await_count, 2)
        self.assertEqual(self.watch.budget_left(), 0)
        self.assertNotIn("private-test-name", str(self.model.complete.await_args_list))
        self.assertNotIn(self.http.label, str(self.model.complete.await_args_list))
        self.assertFalse(self.s.nodes)
        self.assertFalse(self.s.pending())
        self.assertEqual(t["jobs"], [])
        self.watch.read = AsyncMock(return_value=self.good)
        for _ in range(2):
            await self.watch.sample(self.http)
        self.watch.read = AsyncMock(return_value=self.bad)
        c = await self.fire()
        await self.watch.prepare(c)
        self.assertEqual(self.model.complete.await_count, 2)
        self.assertEqual(self.s.task(c["task"])["observation"]["policy"], "local")

    async def test_untrusted_tool_payload_does_not_grant_access(self):
        self.watch.read = AsyncMock(return_value=self.bad)
        self.model.complete.side_effect = [
            '{"tool":"repeat","url":"outside.invalid"}',
            ModelError("provider down"),
        ]
        c = await self.fire()
        await self.watch.prepare(c)
        t = self.s.task(c["task"])
        self.assertEqual(t["status"], "attention")
        self.assertNotIn("outside.invalid", str(t))
        self.assertEqual(t["observation"]["policy"], "local")
        for call in self.watch.read.await_args_list:
            self.assertIn(call.args[0], [self.http, self.disk])
        self.assertTrue(diagnostics.experiment("first")["fallback"])
        self.assertEqual(diagnostics.experiment("first")["after"], 5)

    async def test_deploy_change_checks_its_dependencies(self):
        entry = probes.Target(
            "api-entry",
            "服务版本",
            "python",
            path="/opt/demo/server.py",
            group="service",
        )
        instance = Observer(self.hub, [entry, self.http], False, 0)
        instance.read = AsyncMock(
            side_effect=[
                probes.result(True, "ok", release="a"),
                probes.result(True, "ok", release="b"),
                self.bad,
            ]
        )
        await instance.sample(entry)
        await instance.sample(entry)
        check = attention.inbox(self.s)["releases"][0]
        self.assertEqual((check["checks"], check["status"]), (2, "failed"))
        self.model.complete.assert_not_called()

    async def test_python_parse_only(self):
        t = probes.Target("entry", "检查入口", "python", path="/srv/example/main.py")
        with tempfile.TemporaryDirectory() as tmp:
            f = Path(tmp) / "check.py"
            marker = Path(tmp) / "side-effect"
            object.__setattr__(t, "path", str(f.resolve()))
            f.write_text(
                "from pathlib import Path\nPath(" + repr(str(marker)) + ").touch()\n"
            )
            self.assertTrue(probes.check_release(t)["ok"])
            self.assertFalse(marker.exists())
            f.write_text("def invalid(\n")
            failure = probes.check_release(t)
            self.assertEqual((failure["code"], failure["line"]), ("syntax", 1))
            self.assertNotIn("invalid", str(failure))

    async def test_drop_event_is_local_sanitized_and_not_replayed(self):
        folder = probes.Target("inbox-mac", "Mac 收件", "folder", node="mac")
        observer = Observer(self.hub, [folder], True, 6)
        self.hub.observer = observer
        for node, platform in [("mac", "darwin"), ("windows", "windows")]:
            self.s.hello(node, dict(os=platform, tools=[], protocol=1), node)
        incoming = dict(
            name="demo.csv",
            size=30,
            sha256="1" * 64,
            rows=3,
            fields=2,
            metrics=[dict(index=2, label="金额", min=1, max=4, count=3, sum=7)],
        )

        async def send(data, node="mac"):
            return await self.hub.dispatch(node, node, "file_observed", data)

        with self.assertRaises(UserError):
            await send(incoming, "windows")
        with self.assertRaises(UserError):
            await send(dict(incoming, text="do not send raw contents"))
        with self.assertRaises(UserError):
            await send(dict(incoming, name="../account.csv"))
        with self.assertRaises(UserError):
            await send(
                dict(
                    incoming,
                    metrics=[dict(incoming["metrics"][0], label="unknown name")],
                )
            )
        response = await send(incoming)
        self.assertTrue((await send(incoming))["duplicate"])
        with self.s.db:
            case = attention.claim(self.s, 100)
        await observer.prepare(case)
        self.assertEqual(self.s.task(response["id"])["status"], "attention")
        self.assertIn("金额 | 3 | 7", self.s.task(response["id"])["output"])
        self.model.complete.assert_not_called()
        self.assertNotEqual(
            (await send(dict(incoming, sha256="a" * 64)))["id"], response["id"]
        )
        await self.hub.dispatch(
            "windows",
            "windows",
            "sense_mode",
            dict(source="inbox-mac", mode="off", revision=1),
        )
        with self.assertRaises(UserError):
            await send(dict(incoming, sha256="b" * 64))

    async def test_user_can_dismiss_while_model_runs(self):
        self.watch.read = AsyncMock(return_value=self.bad)
        c = await self.fire()

        async def interrupt(*args):
            with self.s.db:
                attention.review(
                    self.s, "mac", dict(id=c["task"], revision=1, decision="dismiss")
                )
            return '{"tool":"repeat"}'

        self.model.complete.side_effect = interrupt
        await self.watch.prepare(c)
        self.assertEqual(self.s.task(c["task"])["status"], "cancelled")
        self.assertEqual(self.model.complete.await_count, 1)

    async def test_healthy_polling_does_not_spend_budget(self):
        self.watch.read = AsyncMock(return_value=self.good)
        for _ in range(10):
            await self.watch.sample(self.http)
        self.assertEqual(attention.summary(self.s)["pending"], 0)
        self.assertEqual(self.watch.budget_left(), 2)
        self.model.complete.assert_not_called()

    async def test_unmatched_requests_cannot_dispatch_ops_or_read_directories(self):
        for node in ("mac", "windows", "linux"):
            self.s.hello(
                node,
                dict(
                    os={"mac": "darwin", "windows": "windows", "linux": "linux"}[node],
                    cores=4,
                    protocol=1,
                    workflow=1,
                    tools=["selftest"],
                ),
                node,
            )
        folder = probes.Target("inbox-mac", "Mac 收件", "folder", node="mac")
        obs = Observer(self.hub, [folder], True, 6)
        raw = dict(
            name="demo.task.txt", size=20, sha256="a" * 64, intent="unrecognized"
        )
        for req in (
            dict(raw, intent="restart"),
            dict(raw, intent="status", url="http://outside.invalid"),
            dict(raw, intent="selftest", name="payload.csv"),
            dict(raw, text="bad"),
            dict(raw, intent="copy"),
        ):
            with self.assertRaises(UserError):
                await self.hub.dispatch("mac", "mac", "file_observed", req)
        ticket = await self.hub.dispatch("mac", "mac", "file_observed", raw)
        with self.s.db:
            j = attention.claim(self.s, 101)
        await obs.prepare(j)
        t = self.s.task(ticket["id"])
        self.assertEqual((t["status"], t["jobs"]), ("attention", []))
        self.assertIn("未执行", t["output"])
        self.model.complete.assert_not_called()

    async def test_stop_withdraws_outstanding_checks(self):
        import requests_local

        for node, platform in [("mac", "darwin"), ("windows", "windows")]:
            self.s.hello(
                node,
                dict(os=platform, protocol=1, workflow=1, tools=["selftest"]),
                node,
            )
        Observer(
            self.hub, [probes.Target("inbox-mac", "Mac 收件", "folder", node="mac")]
        )
        req = dict(name="fixture.task.txt", size=8, sha256="a" * 64, intent="selftest")
        tid = (await self.hub.dispatch("mac", "mac", "file_observed", req))["id"]
        with self.s.db:
            attention.claim(self.s, 101)
            requests_local.start_checks(self.s, tid, 101)
            job = self.s.poll("windows", {})["job"]
        await self.hub.dispatch(
            "mac", "mac", "decide", dict(id=tid, revision=1, decision="dismiss")
        )
        with self.assertRaises(UserError):
            await self.hub.dispatch(
                "windows",
                "windows",
                "finish",
                dict(id=job["id"], lease=job["lease"], result="late"),
            )
        self.assertTrue(
            all(j["status"] == "cancelled" for j in self.s.task(tid)["jobs"])
        )

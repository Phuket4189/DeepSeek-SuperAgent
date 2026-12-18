"""End-to-end catalog tests on a temporary, restartable database."""

import json
import sys
import tempfile
import unittest
import uuid
from pathlib import Path
from unittest.mock import AsyncMock

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "hub"))
from db import Store, UserError
from plans import TOOLS
from routing import LABELS, SYSTEMS
from server import Hub
from workflows import digest


class CatalogTests(unittest.IsolatedAsyncioTestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.path = Path(tmp.name) / "catalog.sqlite"
        self.start()

    def start(self):
        self.s = Store(self.path)
        self.addCleanup(self.s.db.close)
        self.model = AsyncMock()
        self.model.name = "fixture"
        self.hub = Hub(self.s, self.model)
        for n in LABELS:
            self.s.hello(
                n,
                dict(
                    os=SYSTEMS[n],
                    protocol=1,
                    workflow=1,
                    cores=8,
                    tools=list(TOOLS) + ["document", "chat"],
                ),
                n,
            )

    async def rpc(self, op, node="mac", **data):
        return await self.hub.dispatch(node, node, op, data)

    async def plan(self):
        for t in self.s.pending():
            with self.s.db:
                self.s.start_plan(t)
            await self.hub.plan(t)

    async def take(self, node):
        with self.s.db:
            self.s.schedule()
        return (await self.rpc("poll", node, cores=8)).get("job")

    async def submit(self, text, **kw):
        t = await self.rpc("submit", text=text, nonce=uuid.uuid4().hex, **kw)
        await self.plan()
        return t

    async def finish(self, node, j, text):
        return await self.rpc(
            "finish",
            node,
            id=j["id"],
            lease=j["lease"],
            result=text,
            digest=digest(text),
            input_digest=j.get("input_digest"),
        )

    async def file(self):
        t = await self.submit("生成本周工作文档", target="mac")
        j = await self.take("mac")
        await self.finish("mac", j, "# tag\nprivate-document-body")
        info = await self.rpc("files", "windows")
        self.assertNotIn("private-document-body", str(info))
        return t, info["files"][0]

    async def create_recipe(self):
        attachment = dict(name="private-file.csv", text="city,metric\nprivate-cell,10")
        t = await self.submit("Linux 计算哈希，Mac 保存报告", file=attachment)
        h = await self.take("linux")
        await self.finish("linux", h, h["input_digest"])
        p = await self.take("mac")
        await self.finish("mac", p, p["filetext"])
        title = "公用校验"
        ident = await self.rpc("save_recipe", "windows", id=t["id"], title=title)
        self.assertEqual(ident, await self.rpc("save_recipe", id=t["id"], title=title))
        return ident["id"]

    async def test_copy_checks_source_digest_target_scope_snapshot_and_deduplication(
        self,
    ):
        t, src = await self.file()
        self.assertNotIn(
            "text", await self.rpc("artifact", id=src["id"], metadata_only=True)
        )
        req = dict(
            nonce="transfer-once",
            artifact=src["id"],
            target="linux",
            digest=src["digest"],
        )
        with self.assertRaises(UserError):
            await self.rpc("copy", **dict(req, target="mac"))
        with self.assertRaises(UserError):
            await self.rpc("copy", **dict(req, target="all"))
        with self.assertRaises(UserError):
            await self.rpc("copy", **dict(req, digest="wrong"))
        copy = await self.rpc("copy", **req)
        self.assertEqual(copy, await self.rpc("copy", **req))
        self.assertEqual(copy["thread"], t["thread"])
        await self.plan()
        self.assertIsNone(await self.take("windows"))
        j = await self.take("linux")
        self.assertEqual(digest(j["filetext"]), src["digest"])
        await self.finish("linux", j, j["filetext"])
        row = self.s.task(copy["id"])
        self.assertEqual(row["status"], "done")
        self.assertNotIn("private-document-body", row["output"])
        self.assertEqual(row["jobs"][0]["digest"], src["digest"])
        self.assertEqual(row["usage"]["requests"], 0)
        self.assertEqual(len((await self.rpc("files"))["files"]), 2)
        self.model.complete.assert_not_called()
        with self.assertRaises(UserError):
            await self.rpc("save_recipe", id=copy["id"], title="forbidden")

    async def test_reuse_existing_file_as_an_input_without_exposing_content_to_model(
        self,
    ):
        _, src = await self.file()
        t = await self.rpc(
            "reuse",
            nonce="derive-hash",
            artifact=src["id"],
            digest=src["digest"],
            text="计算附件的 SHA256",
            target="linux",
        )
        await self.plan()
        j = await self.take("linux")
        self.assertEqual(j["action"], "hash")
        self.assertEqual(digest(j["filetext"]), src["digest"])
        await self.finish("linux", j, src["digest"])
        await self.submit("你好", thread=t["thread"], target="windows")
        q = await self.take("windows")
        messages = self.s.model_messages("windows", q)
        self.assertNotIn("private-document-body", str(messages))
        self.assertNotIn(src["digest"], str(messages))
        self.model.decompose.assert_not_called()

    async def test_template_carries_no_input_and_requires_new_attachment_on_replay(
        self,
    ):
        rid = await self.create_recipe()
        resp = await self.rpc("recipes", "windows")
        self.assertEqual(resp["recipes"][0]["requires_file"], 1)
        self.assertNotIn("private", json.dumps(resp))
        self.assertNotIn(
            "private", self.s.one("SELECT steps FROM recipes WHERE id=?", rid)["steps"]
        )
        with self.assertRaises(UserError):
            await self.rpc("replay", recipe=rid, nonce="nobody-here")
        t = await self.rpc(
            "replay",
            "windows",
            recipe=rid,
            nonce="replay-with-new-data",
            file={"name": "new.csv", "text": "x\n9\n"},
            review=True,
        )
        await self.rpc("archive_recipe", id=rid)
        self.assertEqual((await self.rpc("recipes"))["recipes"], [])
        with self.assertRaises(UserError):
            await self.rpc(
                "replay",
                recipe=rid,
                nonce="no-longer-active",
                file={"name": "x.csv", "text": "a"},
            )
        self.s.db.close()
        self.start()
        await self.plan()
        self.assertEqual(self.s.task(t["id"])["status"], "review")
        self.assertIsNone(await self.take("linux"))
        await self.rpc("resume", id=t["id"])
        j = await self.take("linux")
        self.assertEqual(j["filetext"], "x\n9\n")
        await self.finish("linux", j, j["input_digest"])
        out = await self.take("mac")
        self.assertNotIn("private", out["filetext"])
        await self.finish("mac", out, out["filetext"])
        self.assertEqual((await self.rpc("stats"))["replays"], 1)
        await self.rpc("archive_recipe", id=rid, archived=False)
        entry = (await self.rpc("recipes"))["recipes"][0]
        self.assertEqual((entry["runs"], entry["successful"]), (1, 1))
        self.model.plan.assert_not_called()

    async def test_feedback_is_explicit_revocable_and_conflict_checked(self):
        t, _ = await self.file()
        tid = t["id"]
        self.assertEqual((await self.rpc("stats"))["accepted"], 0)
        await self.rpc("feedback", id=tid, rating="accepted", revision=0)
        self.assertEqual((await self.rpc("stats"))["accepted"], 1)
        with self.assertRaises(UserError):
            await self.rpc(
                "feedback",
                "linux",
                id=tid,
                rating="revise",
                reason="missing",
                revision=0,
            )
        await self.rpc(
            "feedback", "linux", id=tid, rating="revise", reason="missing", revision=1
        )
        st = await self.rpc("stats")
        self.assertEqual((st["accepted"], st["revise"]), (0, 1))
        self.assertEqual(st["reasons"][0]["reason"], "missing")
        with self.assertRaises(UserError):
            await self.rpc(
                "feedback", id=tid, rating="revise", reason="unknown", revision=2
            )
        await self.rpc("feedback", id=tid, rating="clear", revision=2)
        self.assertEqual((await self.rpc("stats"))["revise"], 0)
        self.assertEqual(self.s.memories(), [])

    async def test_forged_artifact_and_unfinished_flow_are_not_reusable(self):
        _, src = await self.file()
        self.s.db.execute("UPDATE jobs SET result='forged' WHERE id=?", (src["id"],))
        self.s.db.commit()
        with self.assertRaises(UserError):
            await self.rpc("artifact", id=src["id"])
        with self.assertRaises(UserError):
            await self.rpc(
                "copy",
                nonce="tampered-file",
                artifact=src["id"],
                digest=src["digest"],
                target="linux",
            )
        t = await self.submit("/selftest")
        with self.assertRaises(UserError):
            await self.rpc("save_recipe", id=t["id"], title="unverified")
        with self.assertRaises(UserError):
            await self.rpc("feedback", id=t["id"], rating="accepted", revision=0)

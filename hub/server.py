"""Async hub. The only listener is a local Unix socket restricted to the SSH relay."""

import asyncio
import json
import logging
import os
import signal
import uuid
from pathlib import Path

import attention
import catalog
import inbox_files
import plans
import usage
import workflows
from db import MAX_RESULT, Store, UserError, check, integer
from model import Model, ModelError
from observer import Observer
from routing import LABELS, direct_chat, refine_scope, scope, simple_action

log = logging.getLogger("superagent")
FRAME = 8 * 1024 * 1024


class Hub:
    def __init__(self, store, model):
        self.store = store
        self.model = model
        self.background = set()
        self.sessions = set()
        self.inference = {}
        self.observer = None

    def spawn(self, coro):
        task = asyncio.create_task(coro)
        self.background.add(task)
        task.add_done_callback(self.background.discard)
        return task

    async def plan(self, t):
        s = self.store
        try:
            with s.db:
                if catalog.restore(s, t):
                    s.schedule()
                    return
            has_file = bool(t["filename"])
            text = plans.positive_request(t["text"], has_file)
            review = bool(plans.PREVIEW.match(text))
            compiled = plans.local(text, has_file, t["requested"], t["source"])
            mode = "本地规划"
            if review and not has_file:
                # A model may propose bounded tool identifiers only. A preview never executes on its own.
                try:
                    proposal = await asyncio.wait_for(
                        usage.attributed(
                            s.db,
                            t["id"],
                            "plan",
                            self.model.decompose(
                                plans.PREVIEW.sub("", text), t["source"]
                            ),
                        ),
                        32,
                    )
                    candidate = plans.model_plan(proposal, t["requested"])
                    if compiled and not plans.matches(compiled, candidate):
                        raise plans.PlanError("设备或工具与指令不一致")
                    compiled = candidate
                    mode = "DeepSeek 规划"
                except (plans.PlanError, ModelError, TimeoutError) as exc:
                    if not compiled:
                        raise plans.PlanError(
                            "未得到有效计划，请明确设备和任务。支持设备检查、基准测试、自测、报告和复核。"
                        ) from exc
                    mode = "本地规划回退"
            if review and not compiled:
                raise plans.PlanError("请明确要进行的统计、校验或检查步骤")
            if compiled:
                with s.db:
                    workflows.create(s, t, compiled, mode, review)
                    s.schedule()
                return
            dest = scope(text, t["requested"], t["source"])
            action = simple_action(text, bool(t["filename"]))
            prefer = "auto"
            planner = "本地规则"
            if not action and direct_chat(text):
                action, planner = "chat", "直接对话"
            if not action:
                devices = {
                    k: {f: x.get(f) for f in ("os", "online", "cores", "gpu", "load")}
                    for k, x in s.devices().items()
                }
                try:
                    action, prefer = await asyncio.wait_for(
                        usage.attributed(
                            s.db, t["id"], "plan", self.model.plan(text, devices)
                        ),
                        30,
                    )
                    planner = "DeepSeek 路由"
                except (ModelError, TimeoutError):
                    action = "chat"
                    planner = "规则回退"
            dest = refine_scope(text, t["requested"], dest, action)
            with s.db:
                s.planned(t, action, dest, prefer, planner)
                s.schedule()
        except plans.PlanError as exc:
            with s.db:
                if s.one(
                    "SELECT 1 FROM tasks WHERE id=? AND status='planning'", t["id"]
                ):
                    s.terminal(t["id"], "failed", str(exc))
        except Exception as exc:
            log.error("plan id=%s error=%s", t["id"], type(exc).__name__)
            with s.db:
                if s.one(
                    "SELECT 1 FROM tasks WHERE id=? AND status='planning'", t["id"]
                ):
                    s.terminal(t["id"], "failed", "任务规划失败，请重试")

    async def scheduler(self):
        s = self.store
        while True:
            try:
                with s.db:
                    s.schedule()
                    pending = s.pending()
                    for task in pending:
                        s.start_plan(task)
                for task in pending:
                    self.spawn(self.plan(task))
                for key, request in list(self.inference.items()):
                    if not s.one(
                        "SELECT 1 FROM jobs WHERE id=? AND lease=? AND status='running'",
                        *key,
                    ):
                        self.inference.pop(key, None)
                        request.cancel()
            except Exception as exc:
                log.error("scheduler error=%s", type(exc).__name__)
            await asyncio.sleep(0.35)

    async def infer(self, node, data):
        s = self.store
        with s.db:
            j = s.active(node, data)
            key = (j["id"], j["lease"])
            if key not in self.inference:
                messages = s.model_messages(node, data)
                self.inference[key] = self.spawn(
                    usage.attributed(
                        s.db, j["task"], "answer", self.model.complete(messages)
                    )
                )
        try:
            text = await asyncio.wait_for(asyncio.shield(self.inference[key]), 110)
        except (ModelError, TimeoutError) as exc:
            raise UserError(str(exc) or "模型超时，请重试") from exc
        s.active(node, data)
        check(len(text) <= MAX_RESULT, "模型输出过长，请分段处理")
        return {"text": text}

    async def dispatch(self, node, session, op, data):
        s = self.store
        check(isinstance(data, dict), "请求格式错误")
        with s.db:
            if op == "hello":
                hello = s.hello(node, data, session)
                if self.observer:
                    for probe in self.observer.targets.values():
                        if probe.kind == "terminal" and probe.node == node:
                            self.observer.next[probe.id] = 0
                return hello
            check(s.nodes.get(node, {}).get("session") == session, "此设备会话已更换")
            if op == "poll":
                reply = s.poll(node, data)
                if "inbox_ready" in data:
                    reply["watch_inbox"] = inbox_files.status(s, node, data)
                return reply
            if op == "file_observed":
                return inbox_files.receive(s, node, data)
            if op == "finish":
                return s.finish(node, data)
            if op == "watch":
                info = attention.inbox(s, bool(data.get("history")), data.get("before"))
                if self.observer:
                    info.update(
                        enabled=self.observer.enabled,
                        daily_limit=self.observer.budget,
                        available=self.observer.budget_left(),
                    )
                return info
            if op == "decide":
                return attention.review(s, node, data)
            if op == "sense_mode":
                result = attention.mode(s, data)
                if self.observer:
                    self.observer.next[result["source"]] = 0
                return result
            if op == "files":
                return catalog.files(s, data.get("before"))
            if op == "recipes":
                return catalog.recipes(s, data.get("archived", False))
            if op == "save_recipe":
                return catalog.save_recipe(s, node, data)
            if op == "archive_recipe":
                return catalog.archive_recipe(s, data)
            if op in ("copy", "reuse", "replay"):
                return catalog.submit(s, node, op, data)
            if op == "feedback":
                return catalog.review(s, node, data)
            if op == "stats":
                return catalog.stats(s)
            if op == "submit":
                return s.submit(node, data)
            if op in ("resume", "pause", "retry"):
                return workflows.control(s, node, integer(data.get("id")), op, check)
            if op == "cancel":
                return s.cancel(node, data)
            if op == "note":
                return s.update_note(node, data)
            if op == "memory":
                return s.memory(node, data)
            if op == "forget":
                return s.forget(data)
            if op == "state":
                state = s.state(node, data)
                state["model"] = self.model.name
                return state
            if op == "evidence":
                return workflows.evidence(s, integer(data.get("id")), check)
            if op == "task":
                return s.task(data.get("id"))
            if op == "artifact":
                return s.artifact(data)
            if op == "rename":
                return s.rename(data)
            if op == "archive":
                return s.archive(data)
            check(op == "infer", "不支持的请求")
        return await self.infer(node, data)

    async def handle(self, reader, writer):
        handler = asyncio.current_task()
        self.sessions.add(handler)
        handler.add_done_callback(self.sessions.discard)
        connected = set()
        session = uuid.uuid4().hex
        node = ""
        sem = asyncio.Semaphore(16)

        async def reply(request):
            ident = request.get("id")
            try:
                result = await self.dispatch(
                    node, session, request.get("op"), request.get("data")
                )
                response = {"id": ident, "ok": True, "data": result}
            except UserError as exc:
                response = {"id": ident, "ok": False, "error": str(exc)}
            except Exception as exc:
                log.error("rpc error=%s node=%s", type(exc).__name__, node)
                response = {"id": ident, "ok": False, "error": "服务端处理失败"}
            finally:
                sem.release()
            try:
                writer.write(
                    json.dumps(
                        response,
                        ensure_ascii=False,
                        allow_nan=False,
                        separators=(",", ":"),
                    ).encode()
                    + b"\n"
                )
                await asyncio.wait_for(writer.drain(), 10)
            except (OSError, TimeoutError, ConnectionError):
                writer.close()

        try:
            node = (
                (await asyncio.wait_for(reader.readline(), 5)).decode("ascii").strip()
            )
            if node not in LABELS:
                return
            while True:
                raw = await asyncio.wait_for(reader.readline(), 45)
                if not raw:
                    break
                req = json.loads(raw)
                if not isinstance(req, dict) or type(req.get("id")) is not int:
                    break
                await sem.acquire()
                task = asyncio.create_task(reply(req))
                connected.add(task)
                task.add_done_callback(connected.discard)
        except (
            TimeoutError,
            OSError,
            ValueError,
            ConnectionError,
            UnicodeError,
            RecursionError,
        ):
            pass
        finally:
            if (
                node in self.store.nodes
                and self.store.nodes[node]["session"] == session
            ):
                self.store.nodes[node]["seen"] = 0
            children = list(connected)
            for task in children:
                task.cancel()
            writer.close()
            try:
                await asyncio.gather(*children, return_exceptions=True)
                await writer.wait_closed()
            except (OSError, ConnectionError):
                pass


async def main():
    root = Path(os.getenv("SA_STATE", "/var/lib/superagent"))
    sock = Path(os.getenv("SA_SOCKET", "/run/superagent/hub.sock"))
    sock.unlink(missing_ok=True)
    hub = Hub(Store(root / "shared.sqlite3"), Model())
    cfg = Path(os.getenv("CREDENTIALS_DIRECTORY", "/etc/superagent")) / "watch.json"
    hub.observer = Observer.from_config(hub, cfg)
    log.info(
        "sensing enabled=%s sources=%d", hub.observer.enabled, len(hub.observer.targets)
    )
    server = await asyncio.start_unix_server(hub.handle, str(sock), limit=FRAME)
    sock.chmod(0o660)
    stop = asyncio.Event()
    for sig in (signal.SIGTERM, signal.SIGINT):
        asyncio.get_running_loop().add_signal_handler(sig, stop.set)
    log.info("hub ready model=%s", hub.model.name)
    async with server:
        worker = asyncio.create_task(hub.scheduler())
        hub.spawn(hub.observer.run())
        await stop.wait()
        # Close established sessions before Server.wait_closed() waits on their transports.
        server.close()
        if hasattr(server, "close_clients"):
            server.close_clients()
        pending = [worker, *hub.sessions, *hub.background]
        for task in pending:
            task.cancel()
        await asyncio.gather(*pending, return_exceptions=True)
    hub.store.db.close()


if __name__ == "__main__":
    logging.basicConfig(level=logging.INFO, format="%(levelname)s %(message)s")
    asyncio.run(main())

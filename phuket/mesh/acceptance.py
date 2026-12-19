#!/usr/bin/env python3
"""Four temporary endpoint processes on one host, with no agent, cloud or model account."""

import argparse
import hashlib
import json
import os
import platform
import socket
import subprocess
import tempfile
import time
from pathlib import Path


def check(cond, message):
    if not cond:
        raise RuntimeError(message)


def wait_for(fn, name, seconds=35):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        result = fn()
        if result:
            return result
        time.sleep(0.22)
    raise RuntimeError("timeout: " + name)


def local_endpoint():
    with socket.socket() as sock:
        sock.bind(("127.0.0.1", 0))
        return f"127.0.0.1:{sock.getsockname()[1]}"


class Endpoint:
    def __init__(self, binary, root, name, core=None, tools="analyze,hash"):
        self.binary = str(binary)
        self.dir = root / name
        self.env = {
            k: v for k, v in os.environ.items() if not k.startswith(("SA_", "PHUKET_"))
        }
        self.env["PHUKET_MESH_HOME"] = str(self.dir)
        self.proc = None
        options = ("--listen", local_endpoint()) if not core else ()
        self.id = self.cmd("init", "--name", name, "--tools", tools, *options)["id"]
        if core:
            invite = root / (name + "-join.json")
            auth = core.cmd(
                "invite",
                "--card",
                self.dir / "public-card.json",
                "--pin",
                self.id,
                "--out",
                invite,
                "--tools",
                tools,
            )
            answer = self.cmd("join", "--invite", invite, "--core", core.id)
            check(auth["grant"] == answer["grant"], "pairing")
            self.grant = answer["grant"]

    def cmd(self, *args, refuse=False):
        if self.proc and self.proc.poll() is not None:
            raise RuntimeError(
                "endpoint exited: "
                + self.proc.stderr.read(160).decode("utf-8", "replace")
            )
        r = subprocess.run(
            [self.binary, *map(str, args)],
            cwd=self.dir.parent,
            env=self.env,
            capture_output=True,
            timeout=20,
            check=False,
        )
        if refuse:
            check(r.returncode != 0, "unexpected command acceptance")
            return
        if r.returncode != 0:
            raise RuntimeError(
                args[0] + " failed: " + r.stderr.decode("utf-8", "replace")[:160]
            )
        return json.loads(r.stdout)

    def start(self):
        check(self.proc is None, "already started")
        self.proc = subprocess.Popen(
            [self.binary, "serve", "--duration", "4m", "--port", "0"],
            cwd=self.dir.parent,
            env=self.env,
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
        )

    def crash(self):
        if self.proc:
            if self.proc.poll() is None:
                self.proc.kill()
            self.proc.wait(timeout=15)
            self.proc.stderr.close()
            self.proc = None

    def online(self, size):
        state = self.cmd("status")
        return (
            state["online"]
            and len(state["members"]) == size
            and all(
                m.get("online") and m.get("capability", {}).get("sampled")
                for m in state["members"]
            )
        )

    def view(self, task_id, state=None):
        for job in self.cmd("status")["tasks"]:
            if job["task"] == task_id and (not state or job["state"] == state):
                return self.cmd("show", task_id)
        return None


def trial(binary, root):
    started = time.monotonic()
    tests = []
    core = Endpoint(binary, root, "Primary")
    sender = Endpoint(binary, root, "Origin", core, "")
    worker = Endpoint(binary, root, "Executor", core)
    source = root / "样例.csv"
    source.write_bytes("项目,数量,金额\nA,3,22\nB,5,14\nC,1,10\n".encode())
    original = source.read_bytes()
    edited = original.replace(b"22", b"222")
    endpoints = [core, sender, worker]
    try:
        for p in endpoints:
            p.start()
        wait_for(
            lambda: all(p.online(3) for p in endpoints),
            "three heartbeats and resource probes",
        )
        tests.append("paired_and_sampled")
        core.crash()
        ident = "1" * 32
        sender.cmd(
            "submit", "--file", source, "--prefer-other", "--pause", "--id", ident
        )
        sender.cmd(
            "submit", "--file", source, "--prefer-other", "--pause", "--id", ident
        )
        sender.cmd(
            "submit", "--file", source, "--goal", "changed", "--id", ident, refuse=True
        )
        check(sender.cmd("status")["waiting"] == 1, "outbox")
        source.write_bytes(edited)
        sender.crash()
        sender.start()
        check(sender.cmd("status")["waiting"] == 1, "lost outbox")
        tests.append("offline_idempotence_and_endpoint_restart")
        core.start()
        paused = wait_for(
            lambda: sender.view(ident, "paused"), "restart and paused delivery"
        )
        wait_for(lambda: worker.view(ident, "paused"), "worker sees pause")
        worker.cmd("resume", ident, paused["revision"], refuse=True)
        tests.append("only_origin_controls")
        newcomer = Endpoint(binary, root, "Late", core)
        endpoints.append(newcomer)
        newcomer.start()
        wait_for(lambda: all(p.online(4) for p in endpoints), "new device")
        check(not newcomer.view(ident), "unenrolled at creation")
        sender.cmd("resume", ident, paused["revision"])
        answer = wait_for(lambda: sender.view(ident, "ready"), "verified report")
        check(
            "| 金额 | 3 | 0 | 46 |" in answer["report"]
            and "222" not in answer["report"].split("## 输入校验")[0],
            "snapshot mismatch",
        )
        check(
            answer["digest"] == hashlib.sha256(answer["report"].encode()).hexdigest(),
            "report identity",
        )
        check(
            answer["executor"] in {core.id, worker.id}
            and len(answer["candidates"]) == 3,
            "unauthorized route",
        )
        check(source.read_bytes() == edited, "overwrote later input")
        for ep in endpoints[:3]:
            copy = wait_for(lambda ep=ep: ep.view(ident, "ready"), "report delivery")
            check(answer == copy, "nonidentical views")
        check(not newcomer.view(ident), "history leaked")
        tests.extend(["frozen_audience", "original_snapshot", "matching_reports"])
        second = worker.cmd(
            "submit",
            "--mode",
            "hash",
            "--file",
            source,
            "--peers",
            sender.id,
            "--prefer-other",
        )["task"]
        view = wait_for(lambda: worker.view(second, "ready"), "peer handoff")
        check(
            view["executor"] == core.id
            and view["input_sha256"] == hashlib.sha256(edited).hexdigest(),
            "preference and tool filter",
        )
        check(not newcomer.view(second), "outside explicit audience")
        tests.append("explicit_scope_and_remote_worker")
        blocked_os = "linux" if platform.system() != "Linux" else "darwin"
        unsupported = core.cmd("submit", "--file", source, "--platform", blocked_os)[
            "task"
        ]
        v = wait_for(
            lambda: core.view(unsupported, "waiting"), "unsupported OS holds job"
        )
        check(all(not c.get("eligible") for c in v["candidates"]), "incorrect platform")
        core.cmd("cancel", unsupported, v["revision"])
        wait_for(lambda: core.view(unsupported, "cancelled"), "cancel")
        tests.append("capability_wait_and_cancel")
        core.cmd("revoke", "--device", newcomer.id, "--grant", newcomer.grant)
        wait_for(lambda: len(core.cmd("status")["members"]) == 3, "revocation")
        worker.crash()
        worker.start()
        check(worker.view(ident, "ready") == answer, "lost local report")
        tests.extend(["revocation", "durable_report"])
        return {
            "success": True,
            "tests": tests,
            "elapsed_seconds": round(time.monotonic() - started, 2),
            "platform": platform.system(),
            "processes": 4,
            "physical_hosts": 1,
            "payload_sha256": hashlib.sha256(original).hexdigest(),
            "report_sha256": answer["digest"],
        }
    finally:
        for ep in reversed(endpoints):
            ep.crash()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="phuket-fleet-") as temp:
        result = trial(args.binary.resolve(), Path(temp))
    print(json.dumps(result, indent=2))


if __name__ == "__main__":
    main()

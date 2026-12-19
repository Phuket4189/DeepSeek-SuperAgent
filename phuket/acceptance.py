#!/usr/bin/env python3
"""Exercise the installed binary without a Hub, real account, network model or user files."""

import argparse
import concurrent.futures
import contextlib
import hashlib
import http.client
import json
import os
import platform
import sqlite3
import subprocess
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import urlsplit

DATA = "项目,数量,金额\r\nprivate-row-marker,3,22\r\nB,5,14\r\nC,1,10\r\n".encode()
FIXTURE = "test-provider-only"


def check(value, message):
    if not value:
        raise RuntimeError(message)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def until(fn, message, seconds=25):
    end = time.monotonic() + seconds
    while time.monotonic() < end:
        value = fn()
        if value:
            return value
        time.sleep(0.04)
    raise RuntimeError(message)


class Provider(BaseHTTPRequestHandler):
    def log_message(self, *_):
        pass

    def do_POST(self):
        raw = self.rfile.read(int(self.headers.get("Content-Length", 0)))
        doc = json.loads(raw)
        inputs = json.loads(doc["messages"][-1]["content"])
        goal = inputs["goal"]
        planning = "required" in inputs
        ok = (
            self.path == "/v1/chat/completions"
            and self.headers.get("Authorization") == "Bearer " + FIXTURE
            and doc["model"] == "fixture"
            and not doc["stream"]
            and FIXTURE.encode() not in raw
            and b"private-row-marker" not in raw
            and set(inputs) == {"goal", "required" if planning else "local_statistics"}
        )
        if not planning and goal != "text":
            ok = ok and "| 金额 | 3 | 0 | 46 |" in inputs["local_statistics"]
        with self.server.lock:
            seen = self.server.calls
            seen.append((goal, planning, ok))
            if goal in self.server.gates and sum(s[0] == goal for s in seen) == 1:
                received, resume = self.server.gates[goal]
            else:
                received, resume = None, None
        if received:
            received.set()
            resume.wait(45)
        if planning:
            steps = ["publish", "verify"] if goal == "bad-plan" else inputs["required"]
            answer = json.dumps({"steps": steps})
        else:
            answer = "演示文本。" if goal == "text" else "合计 46。"
        payload = json.dumps(
            {
                "choices": [{"finish_reason": "stop", "message": {"content": answer}}],
                "usage": {"total_tokens": 17 if planning else 13},
            }
        ).encode()
        with contextlib.suppress(ConnectionError, OSError):
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(payload)))
            self.end_headers()
            self.wfile.write(payload)


@contextlib.contextmanager
def fixture():
    with ThreadingHTTPServer(("127.0.0.1", 0), Provider) as server:
        server.calls = []
        server.lock = threading.Lock()
        server.gates = {
            k: (threading.Event(), threading.Event())
            for k in ("interrupted", "withdraw")
        }
        worker = threading.Thread(
            target=server.serve_forever, args=(0.05,), daemon=True
        )
        worker.start()
        try:
            yield server
        finally:
            for _, release in server.gates.values():
                release.set()
            server.shutdown()
            worker.join(5)


class App:
    def __init__(self, binary, directory):
        self.binary = str(binary.resolve())
        self.home = directory / "本机 core"
        self.env = {
            k: v for k, v in os.environ.items() if not k.startswith(("PHUKET_", "SA_"))
        }
        self.env["PHUKET_HOME"] = str(self.home)
        self.endpoint = self.home / "endpoint.json"
        self.proc = None
        self.address = None
        self.session = None

    def cli(self, *args, reject=False, text=False):
        r = subprocess.run(
            [self.binary, *map(str, args)],
            env=self.env,
            capture_output=True,
            timeout=25,
            check=False,
        )
        if reject:
            check(r.returncode != 0, "unexpectedly accepted " + args[0])
            return
        check(
            r.returncode == 0,
            args[0] + " failed: " + r.stderr.decode("utf-8", "replace")[:160],
        )
        return r.stdout.decode().strip() if text else json.loads(r.stdout)

    def start(self, provider=None):
        env = self.env.copy()
        cmd = [self.binary, "serve", "--port", "0"]
        if provider:
            cmd.append("--key-stdin")
            env["PHUKET_BASE_URL"] = f"http://127.0.0.1:{provider.server_port}/v1"
            env["PHUKET_MODEL"] = "fixture"
        old = self.endpoint.read_bytes() if self.endpoint.exists() else None
        self.proc = subprocess.Popen(
            cmd,
            env=env,
            stdin=subprocess.PIPE,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
        )
        if provider:
            self.proc.stdin.write((FIXTURE + "\n").encode())
        self.proc.stdin.close()

        def ready():
            if self.proc.poll() is not None:
                raise RuntimeError(
                    "start failed: "
                    + self.proc.stderr.read(240).decode("utf-8", "replace")
                )
            try:
                return self.endpoint.read_bytes() != old
            except FileNotFoundError:
                return False

        until(ready, "no new local endpoint")
        url = urlsplit(self.cli("url", text=True))
        check(
            url.hostname == "127.0.0.1" and url.fragment.startswith("ticket="),
            "bad URL",
        )
        self.address = url.netloc
        ticket = url.fragment[7:]
        self.session = self.post({}, path="/session", token=ticket)["session"]
        self.post({}, path="/session", token=ticket, status=403)
        if os.name != "nt":
            check(
                self.endpoint.stat().st_mode & 0o077 == 0,
                "other users can read endpoint",
            )
        return self.cli("status")

    def finish(self, crash=False):
        if self.proc is None:
            return
        if self.proc.poll() is None:
            if crash:
                self.proc.kill()
            else:
                self.cli("stop")
        result = self.proc.wait(timeout=15)
        self.proc.stderr.close()
        self.proc = None
        if not crash:
            check(result == 0 and not self.endpoint.exists(), "unclean shutdown")

    def cleanup(self):
        if self.proc:
            if self.proc.poll() is None:
                self.proc.kill()
            self.proc.wait(timeout=15)
            self.proc.stderr.close()

    def post(self, body, path="/v1", token=None, status=200, origin=None):
        headers = {
            "Content-Type": "application/json",
            "X-Phuket-Session": self.session if token is None else token,
        }
        if origin:
            headers["Origin"] = origin
        conn = http.client.HTTPConnection(self.address, timeout=15)
        try:
            conn.request("POST", path, json.dumps(body), headers)
            r = conn.getresponse()
            raw = r.read()
            if status is None:
                return r.status
            check(
                r.status == status,
                f"{body.get('op', 'exchange')} expected {status} got {r.status}",
            )
            check(
                FIXTURE.encode() not in raw and b"private-row-marker" not in raw,
                "disclosure to browser",
            )
            return json.loads(raw)
        finally:
            conn.close()

    def state(self, t, expected):
        def fetch():
            row = self.post({"op": "task", "id": t["id"]})
            if row["state"] == expected:
                return row
            if row["state"] in {
                "done",
                "failed",
                "rejected",
                "revoked",
                "cancelled",
                "uncertain",
                "blocked",
            }:
                raise RuntimeError(
                    "expected "
                    + expected
                    + ", found "
                    + row["state"]
                    + " "
                    + row.get("error", "")
                )

        return until(fetch, "timed out waiting for " + expected)

    def act(self, t, action):
        return self.cli("act", t["id"], t["revision"], action, t.get("digest", ""))

    @property
    def outputs(self):
        return sorted((self.home / "outputs").iterdir())


def exercise(app, root, model):
    passed = []
    src = root / "订单.csv"
    src.write_bytes(DATA)
    info = app.start()
    check(not info["provider"] and not info["tasks"], "not an empty offline profile")
    app.cli("serve", "--port", 0, reject=True)
    app.post({"op": "state"}, token="", status=403)
    app.post({"op": "state"}, origin="https://outside.invalid", status=403)
    for op in ("ticket", "stop"):
        app.post({"op": op}, status=403)
    app.post({"op": "state", "extra": "invalid"}, status=400)
    app.cli("submit", "--file", src, "--model", reject=True)
    passed.append("offline_profile_and_session_boundary")
    for name, body in [
        ("../escape.md", "x"),
        ("a.txt", "x" * (192 * 1024 + 1)),
        ("token.txt", "password=fixture"),
        ("z.bin", "abc"),
    ]:
        app.post(
            {
                "op": "submit",
                "submit": {
                    "goal": "read",
                    "name": name,
                    "mode": "analyze",
                    "body": body,
                    "nonce": "test-input",
                },
            },
            status=422,
        )
    check(not app.cli("status")["tasks"], "invalid task created")
    passed.append("input_and_permission_boundary")
    submit = (
        "submit",
        "--file",
        src,
        "--goal",
        "核对订单",
        "--pause",
        "--nonce",
        "same-request",
    )
    t = app.cli(*submit)
    check(t["state"] == "paused" and t["input_sha256"] == digest(DATA), "bad snapshot")
    old_session = app.session
    app.finish(crash=True)
    again = app.start()
    app.post({"op": "state"}, token=old_session, status=403)
    check(
        again["device"] == info["device"] and app.cli(*submit) == t,
        "restart lost identity or duplicate task",
    )
    app.cli(
        "submit",
        "--file",
        src,
        "--nonce",
        "same-request",
        "--goal",
        "different",
        reject=True,
    )
    updated = DATA.replace(b"22", b"32")
    src.write_bytes(updated)
    app.act(t, "resume")
    view = app.state(t, "review")
    check(
        not app.outputs
        and view["model_attempts"] == 0
        and view["digest"] == digest(view["draft"].encode())
        and "| 金额 | 3 | 0 | 46 |" in view["draft"]
        and "| 数量 | 3 | 0 | 9 |" in view["draft"]
        and all(s["status"] == "done" for s in view["steps"]),
        "wrong snapshot or early publication",
    )
    passed.extend(
        [
            "hard_restart_device_pause_and_nonce",
            "snapshot_survives_user_edit",
            "tool_and_independent_verification",
        ]
    )
    control = {
        "id": t["id"],
        "action": "approve",
        "revision": view["revision"],
        "digest": view["digest"],
    }
    for change in [{"revision": 1}, {"digest": "0" * 64}]:
        app.post({"op": "control", "control": dict(control, **change)}, status=409)
    check(not app.outputs, "stale approval wrote")
    with concurrent.futures.ThreadPoolExecutor(max_workers=6) as pool:
        outcomes = list(
            pool.map(
                lambda _: app.post({"op": "control", "control": control}, status=None),
                range(6),
            )
        )
    check(sorted(outcomes) == [200] + [409] * 5, "approval race")
    done = app.state(t, "done")
    output = app.home / "outputs" / done["output"]
    check(
        app.outputs == [output] and output.read_bytes() == view["draft"].encode(),
        "bad publication",
    )
    check(src.read_bytes() == updated, "overwrote the user's new edit")
    events = app.cli("events", t["id"])
    check(
        [e["revision"] for e in events] == list(range(1, done["revision"] + 1)),
        "event gap",
    )
    check(
        app.post({"op": "watch", "after": events[-2]["seq"]}) == [events[-1]],
        "cursor gap",
    )
    app.finish(crash=True)
    app.start()
    check(app.cli("show", t["id"]) == done and app.outputs == [output], "lost receipt")
    request = {"op": "download", "id": t["id"]}
    check(app.post(request)["body"] == view["draft"], "wrong download")
    tamper = b"x" * output.stat().st_size
    output.write_bytes(tamper)
    app.post(request, status=409)
    passed.extend(
        [
            "revision_and_digest",
            "one_publication_six_racing_approvals",
            "durable_receipt_and_events",
            "tampered_download_denied",
        ]
    )

    reject = app.state(app.cli("submit", "--file", src, "--mode", "hash"), "review")
    check(app.act(reject, "reject")["state"] == "rejected", "reject failed")
    cancel = app.cli("submit", "--file", src, "--pause")
    check(app.act(cancel, "cancel")["state"] == "cancelled", "cancel failed")
    app.cli("act", cancel["id"], cancel["revision"], "resume", reject=True)
    passed.append("rejection_and_cancellation")
    src.write_bytes(DATA)
    app.finish()
    app.start(model)

    def online(name):
        return app.cli("submit", "--file", src, "--model", "--goal", name)

    bad = app.state(online("bad-plan"), "failed")
    check(
        len(bad["steps"]) == 1 and not bad.get("draft") and bad["model_attempts"] == 1,
        "untrusted plan executed",
    )
    passed.append("forbid_model_publication")
    live = online("withdraw")
    check(model.gates["withdraw"][0].wait(8), "fixture not reached")
    revoked = app.act(app.state(live, "active"), "revoke")
    model.gates["withdraw"][1].set()
    check(
        revoked["state"] == "revoked" and revoked["unknown_usage"],
        "late result accepted",
    )
    interrupted = online("interrupted")
    check(model.gates["interrupted"][0].wait(8), "no model step")
    app.finish(crash=True)
    model.gates["interrupted"][1].set()
    app.start(model)
    uncertain = app.state(interrupted, "uncertain")
    app.cli("act", uncertain["id"], uncertain["revision"], "resume", reject=True)
    text = app.cli("submit", "--mode", "compose", "--model", "--goal", "text")
    composed = app.state(text, "review")
    check(
        "演示文本" in composed["draft"] and composed["tokens"] == 30, "bad composition"
    )
    app.act(composed, "reject")
    check(app.cli("show", revoked["id"]) == revoked, "revocation lost")
    check(sum(e[0] == "interrupted" for e in model.calls) == 1, "blind retry")
    app.act(uncertain, "confirm_retry")
    after = app.state(interrupted, "review")
    check(
        after["model_attempts"] == 3
        and after["unknown_usage"]
        and after["tokens"] == 30
        and "合计 46。" in after["draft"],
        "wrong model recovery",
    )
    check(
        len(model.calls) == 7 and all(c[2] for c in model.calls),
        "unexpected model input or billing",
    )
    app.act(after, "revoke")
    passed.extend(
        [
            "revoke_in_flight",
            "unknown_charge_requires_consent",
            "model_plan_and_compose",
            "limited_model_input",
        ]
    )
    app.finish()
    with contextlib.closing(
        sqlite3.connect(
            (app.home / "local.sqlite").resolve().as_uri() + "?mode=ro", uri=True
        )
    ) as db:
        check(
            db.execute("PRAGMA integrity_check").fetchone() == ("ok",),
            "database integrity",
        )
        check(
            not db.execute(
                "SELECT 1 FROM inputs WHERE task IN (?,?)", (revoked["id"], after["id"])
            ).fetchone(),
            "revoked input still in live table",
        )
        check(
            not db.execute(
                "SELECT 1 FROM tasks WHERE instr(doc, ?)>0", (FIXTURE,)
            ).fetchone(),
            "credential persisted",
        )
    check(
        app.outputs == [output]
        and output.read_bytes() == tamper
        and src.read_bytes() == DATA,
        "unexpected filesystem effects",
    )
    passed.append("database_and_final_disk_state")
    return {
        "version": info["version"],
        "checks": passed,
        "published": 1,
        "fixture_calls": len(model.calls),
        "external_model_calls": 0,
        "snapshot_sha256": digest(DATA),
        "artifact_sha256": done["digest"],
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("binary", type=Path)
    parser.add_argument("--rounds", type=int, default=1)
    args = parser.parse_args()
    if not 1 <= args.rounds <= 100:
        parser.error("rounds must be 1..100")
    start = time.monotonic()
    previous = None
    for _ in range(args.rounds):
        with (
            tempfile.TemporaryDirectory(prefix="phuket-single-") as temp,
            fixture() as model,
        ):
            app = App(args.binary, Path(temp))
            try:
                result = exercise(app, Path(temp), model)
            finally:
                app.cleanup()
            check(previous is None or previous == result, "inconsistent rounds")
            previous = result
    result.update(
        platform=platform.system(),
        arch=platform.machine(),
        rounds=args.rounds,
        elapsed_seconds=round(time.monotonic() - start, 3),
        binary_sha256=digest(args.binary.read_bytes()),
        success=True,
    )
    print(json.dumps(result, ensure_ascii=False, indent=2))


if __name__ == "__main__":
    main()

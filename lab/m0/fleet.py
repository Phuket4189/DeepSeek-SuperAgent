"""Start independent local voters. The driver controls failure timing, never picks a leader."""

import json
import os
import queue
import subprocess
import tempfile
import threading
import time
from pathlib import Path


def check(ok, detail):
    if not ok:
        raise RuntimeError(detail)


def expect(response, *codes):
    check(response.get("code") in codes, f"expected {codes}; got {response}")
    return response


def read_lines(stream, lines):
    for line in stream:
        lines.put(line)
    lines.put(None)


class Voter:
    def __init__(self, binary, folder, name, address):
        self.name, self.folder = name, folder
        folder.mkdir(exist_ok=True)
        (folder / ".m0-home").write_text("synthetic-" + name, encoding="ascii")
        self.log = folder / "stderr"
        # Keep real account credentials and model configuration out of the lab.
        env = {
            k: v
            for k, v in os.environ.items()
            if k
            in (
                "SYSTEMROOT",
                "SystemRoot",
                "WINDIR",
                "TMP",
                "TEMP",
                "TZ",
                "LD_LIBRARY_PATH",
                "GORACE",
            )
        }
        with self.log.open("w", encoding="utf-8") as log:
            self.p = subprocess.Popen(
                [str(binary), "-id", name, "-bind", address],
                cwd=folder,
                env=env,
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=log,
                encoding="utf-8",
                bufsize=1,
            )
        self.lines = queue.Queue()
        self.reader = threading.Thread(
            target=read_lines, args=(self.p.stdout, self.lines), daemon=True
        )
        self.reader.start()

    def receive(self, crash=0):
        try:
            line = self.lines.get(timeout=12)
        except queue.Empty as exc:
            raise TimeoutError(f"no reply from voter {self.name}") from exc
        if line is None:
            rc = self.p.wait(timeout=4)
            if crash and rc == crash:
                return {"code": "CRASH", "exit": rc}
            raise RuntimeError(f"{self.name} exited {rc} {self.log.read_text()[-440:]}")
        check(not crash, f"voter {self.name} survived injected crash: {line[:180]}")
        return json.loads(line)

    def request(self, value, crash=0):
        self.p.stdin.write(json.dumps(value, separators=(",", ":")) + "\n")
        self.p.stdin.flush()
        return self.receive(crash)

    def close(self, hard=False):
        try:
            if self.p.poll() is None:
                if hard:
                    self.p.kill()
                else:
                    self.p.stdin.close()
                try:
                    self.p.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    self.p.kill()
                    self.p.wait(timeout=5)
                    raise
        finally:
            self.reader.join(timeout=2)
            self.p.stdin.close()
            self.p.stdout.close()
        if not hard:
            check(
                self.p.returncode == 0,
                f"{self.name} exit {self.p.returncode}: {self.log.read_text()[-420:]}",
            )


class Fleet:
    def __init__(self, binary, members="abc", priority="ab"):
        self.binary = Path(binary).resolve(strict=True)
        self.members = members
        self.voters, self.isolated = {}, set()
        self.topology = {
            "config": {
                "group": "isolated-orders",
                "members": [
                    {
                        "id": n,
                        "kernel": "codex" if n == "a" else "phuket",
                        "model": n in priority,
                        "review": n == "c" or len(members) == 1,
                    }
                    for n in members
                ],
                "priority": list(priority),
            },
            "peers": {},
        }
        self.group = self.topology["config"]["group"]
        self.sequence = 0

    def __enter__(self):
        self.temp = tempfile.TemporaryDirectory(prefix="phuket-m0-")
        self.path = Path(self.temp.name)
        try:
            for name in self.members:
                self.spawn(name)
            for node in self.voters.values():
                expect(node.request(self.topology), "OK")
            check(
                len({n.p.pid for n in self.voters.values()}) == len(self.members), "shared process"
            )
            return self
        except BaseException:
            self.__exit__(True, None, None)
            raise

    def __exit__(self, exc, _value, _tb):
        errors = []
        try:
            for node in self.voters.values():
                try:
                    node.close(hard=bool(exc))
                except Exception as err:
                    errors.append(err)
        finally:
            self.temp.cleanup()
        if not exc and errors:
            raise errors[0]

    def spawn(self, name):
        old = self.topology["peers"].get(name)
        bind = old["address"] if old else "127.0.0.1:0"
        self.voters[name] = node = Voter(self.binary, self.path / name, name, bind)
        endpoint = node.receive()
        check(endpoint["address"].startswith("127.0.0.1:"), "expected loopback")
        if old:
            check(endpoint == old, "restart changed endpoint identity")
            expect(node.request(self.topology), "OK")
        else:
            self.topology["peers"][name] = endpoint

    def call(self, name, action, crash=0, **params):
        return self.voters[name].request(dict(type=action, **params), crash)

    def kill(self, name):
        self.voters.pop(name).close(hard=True)
        self.isolated.discard(name)

    def isolate(self, name, enabled=True):
        expect(self.call(name, "cut", isolated=enabled), "OK")
        if enabled:
            self.isolated.add(name)
        else:
            self.isolated.discard(name)

    def views(self):
        return {name: self.call(name, "view") for name in self.voters}

    def until(self, label, predicate, timeout=12):
        end = time.monotonic() + timeout
        while True:
            views = self.views()
            if predicate(views):
                return views
            if time.monotonic() > end:
                brief = {
                    k: (
                        v["leader"],
                        v["state"]["core"],
                        v["state"]["epoch"],
                        len(v["state"]["events"] or []),
                    )
                    for k, v in views.items()
                }
                raise TimeoutError(f"{label}: {brief}")
            time.sleep(0.025)

    def sync(self, core=None):
        online = sorted(set(self.voters) - self.isolated)
        check(online, "no peers")

        def converged(views):
            first = views[online[0]]
            leader = first["leader"]
            if (
                leader not in online
                or views[leader]["role"] != "Leader"
                or not first["state"]["core"]
                or (core and core != first["state"]["core"])
            ):
                return False
            if any(
                views[k]["leader"] != leader or views[k]["state"] != first["state"] for k in online
            ):
                return False
            # Finalize our observation *after* a replicated barrier. Equal,
            # stale follower views cannot satisfy post-crash assertions.
            committed = self.call(leader, "confirm")
            return committed.get("leader") == leader and committed["state"] == first["state"]

        return self.until(f"converge to {core} on {online}", converged)[online[0]]["state"]

    def command(self, state, task, op, **params):
        self.sequence += 1
        record = state["tasks"].get(task, {})
        command = {
            "v": 1,
            "group": self.group,
            "id": f"request-{self.sequence}",
            "op": op,
            "epoch": state["epoch"],
            "task": task,
            "revision": record.get("revision", 0),
        }
        for k in ("input", "attempt", "change", "checkpoint", "review", "effect"):
            if record.get(k):
                command[k] = record[k]
        command.update(params)
        return command

"""One explicitly requested disposable cross-platform M0 trial.

The caller pre-stages the three field-tagged binaries. No credentials are
stored in this profile and no network discovery is performed. The local machine is
a macOS voter. The remote voters use the operator's existing authenticated
SSH access to the same tailnet addresses pinned by the lab.
"""

import argparse
import concurrent.futures
import ipaddress
import json
import os
import queue
import re
import subprocess as sp
import threading
import time
from pathlib import Path

from fleet import Fleet, Voter, check, expect, read_lines
from rehearse import check_target, handoff, issue
from verify_field import verify, verify_group


def mark(*line):
    print(round(time.monotonic() - clock, 2), *line, flush=True)


def safe_address(ip):
    check(isinstance(ip, str), "an IPv4 address is required")
    addr = ipaddress.ip_address(ip)
    # RFC 6598 shared address range, not arbitrary private or public hosts.
    check(addr in ipaddress.ip_network((0x64400000, 10)), "not a trial address")
    return str(addr)


def validate(profile):
    check(set(profile) == set("abc"), "three fixed roles required")
    check(set(profile["a"]) == {"ip"}, "unknown local profile field")
    addresses = {k: safe_address(v["ip"]) for k, v in profile.items()}
    check(len(set(addresses.values())) == 3, "duplicate device")
    for k, platform in {"b": "win", "c": "linux"}.items():
        h = profile[k]
        check(
            set(h) == {"dir", "os", "target", "ip"} and h["os"] == platform,
            "invalid profile fields",
        )
        user, sep, host = h["target"].partition("@")
        check(
            sep
            and host == addresses[k]
            and re.fullmatch(r"[A-Za-z0-9_][A-Za-z0-9_.-]{0,60}", user),
            "provide the confirmed account and matching IP",
        )
        root = h["dir"]
        if k == "b":
            check(
                re.fullmatch(
                    r"[A-Z]:/Users/[A-Za-z0-9_-][A-Za-z0-9_.-]*/AppData/Local/Temp/phuket-vote-[a-f0-9]{32}",
                    root,
                ),
                "expected an isolated Windows temporary folder",
            )
        else:
            check(
                re.fullmatch(r"/tmp/phuket-vote-[a-f0-9]{32}", root),
                "expected an isolated Linux temporary folder",
            )
    return addresses


def connection(h):
    switches = [
        "ssh",
        "-T",
        "-o",
        "StrictHostKeyChecking=yes",
        "-o",
        "BatchMode=yes",
        "-o",
        "ConnectTimeout=9",
    ]
    if controls:
        switches.extend(["-S", str(controls / ("ctl-" + h["os"]))])
    return [*switches, h["target"]]


def prepare_folders():
    # Only fresh names under the operator's staging folders. No remote
    # deletion and no user-configurable command on the device protocol.
    for name in ("b", "c"):
        h = hosts[name]
        if name == "b":
            command = (
                'powershell.exe -NoLogo -NoProfile -NonInteractive -Command "'
                "$ErrorActionPreference='Stop';"
                f"$d=Join-Path '{h['dir']}' '{folder}';"
                "New-Item -Path $d -ItemType Directory | Out-Null;"
                "[IO.File]::WriteAllText((Join-Path $d '.m0-home'),'synthetic-b',[Text.Encoding]::ASCII)\""
            )
        else:
            command = (
                f"set -eu; umask 077; cd '{h['dir']}'; mkdir -m700 '{folder}'; "
                f"printf 'synthetic-c' > '{folder}/.m0-home'"
            )
        result = sp.run(
            [*connection(h), command],
            stdin=sp.DEVNULL,
            capture_output=True,
            timeout=25,
            check=False,
        )
        check(result.returncode == 0, "could not create new trial folder for " + name)


class Physical(Voter):
    def __init__(self, ident, profile, old):
        self.name = ident
        self.folder = profile
        profile.mkdir(exist_ok=True)
        self.log = profile / "stderr"
        address = old["address"] if old else ips[ident] + ":0"
        args = ["-id", ident, "-trial-peers", pinned, "-bind", address]
        h = hosts[ident]
        env = {"PATH": os.environ["PATH"], "TMPDIR": str(profile)}
        if ident == "a":
            (profile / ".m0-home").write_text("synthetic-a")
            cmd = [str(binary), *args]
        else:
            cmd = connection(h)
            if ident == "b":
                wd = (h["dir"] + "/" + folder).replace("/", "\\")
                cmd.append(
                    'cmd.exe /d /s /c "cd /d '
                    + wd
                    + " && ..\\peer-windows-amd64.exe "
                    + " ".join(args)
                    + '"'
                )
            else:
                cmd.append(
                    "cd "
                    + h["dir"]
                    + "/"
                    + folder
                    + " && exec ../peer-linux "
                    + " ".join(args)
                )
        with self.log.open("a", encoding="utf-8") as log:
            self.p = sp.Popen(
                cmd,
                stdin=sp.PIPE,
                stdout=sp.PIPE,
                stderr=log,
                cwd=profile,
                env=env,
                text=True,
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
            line = self.lines.get(timeout=25)
        except queue.Empty:
            raise TimeoutError("peer wait " + self.name)
        if line is None:
            raise RuntimeError(
                "peer exited " + self.name + " " + str(self.p.wait(timeout=5))
            )
        if crash:
            raise RuntimeError("fault survived")
        return json.loads(line)

    def close(self, hard=False):
        try:
            if self.p.poll() is None:
                if self.name == "a" and hard:
                    self.p.kill()
                else:
                    try:
                        self.p.stdin.close()
                    except BrokenPipeError:
                        pass
                try:
                    self.p.wait(timeout=16)
                except sp.TimeoutExpired:
                    self.p.kill()
                    self.p.wait(timeout=5)
        finally:
            self.reader.join(timeout=2)
            self.p.stdout.close()
            try:
                self.p.stdin.close()
            except BrokenPipeError:
                pass


class Field(Fleet):
    def __init__(self):
        super().__init__(binary)
        self.path = destination / folder
        self.path.mkdir()
        self.pool = concurrent.futures.ThreadPoolExecutor(max_workers=3)

    def __enter__(self):
        try:
            for k in "abc":
                self.spawn(k)
            for k, agent in self.voters.items():
                expect(agent.request(self.topology), "OK")
            mark("mTLS endpoints configured")
            return self
        except BaseException:
            self.__exit__(True, None, None)
            raise

    def __exit__(self, *exc):
        for x in self.voters.values():
            x.close()
        self.pool.shutdown()

    def spawn(self, k):
        old = self.topology["peers"].get(k)
        node = Physical(k, self.path / k, old)
        self.voters[k] = node
        endpoint = node.receive()
        address, separator, port = endpoint["address"].partition(":")
        check(
            address == ips[k]
            and separator
            and re.fullmatch(r"[0-9]{4,5}", port)
            and 1024 <= int(port) <= 65535,
            "unexpected bind",
        )
        if old:
            check(old == endpoint, "identity drift")
            expect(node.request(self.topology), "OK")
        else:
            self.topology["peers"][k] = endpoint
        mark("voter started", k)

    def views(self):
        ids = list(self.voters)
        return dict(zip(ids, self.pool.map(lambda k: self.call(k, "view"), ids)))

    def until(self, label, predicate, timeout=60):
        start = time.monotonic()
        prev = None
        while True:
            v = self.views()
            state = ",".join(
                k
                + "="
                + str(w["leader"] or "-")
                + "/"
                + str(w["state"]["core"] or "-")
                + "/"
                + str(w["state"]["epoch"])
                for k, w in v.items()
            )
            if state != prev:
                mark("leader/core/term", state)
                prev = state
            if predicate(v):
                return v
            if time.monotonic() - start > timeout:
                raise TimeoutError(label)
            time.sleep(0.20)

    def kill(self, name):
        super().kill(name)
        mark("process stopped", name)


def negative(f):
    initial = f.sync("a")
    reading = f.call("c", "probe", task="blocked")
    old = f.command(initial, "blocked", "open", destination="c")
    f.isolate("a")
    mark("a isolated")
    second = f.sync("b")
    check(second["epoch"] > initial["epoch"], "no takeover")
    f.until("minority leader", lambda v: not v["a"]["leader"])
    expect(f.call("a", "observe", cmd=old, reading=reading), "NO_LEADER", "UNCONFIRMED")
    f.isolate("b")
    f.until("no quorum", lambda v: all(not x["leader"] for x in v.values()))
    denied = []
    for k in "abc":
        req = f.command(second, "blocked", "open", destination="c")
        answer = expect(
            f.call(k, "observe", cmd=req, reading=reading), "NO_LEADER", "UNCONFIRMED"
        )
        denied.append(answer["code"])
    for k in "ab":
        f.isolate(k, False)
    final = f.sync("a")
    stale = expect(f.call("a", "observe", cmd=old, reading=reading), "STALE_EPOCH")
    check(
        "blocked" not in final["tasks"] and final["epoch"] > second["epoch"],
        "partition created job",
    )
    check(f.call("c", "probe", task="blocked")["writes"] == 0, "unexpected target")
    return {
        "case": "real-partition",
        "epochs": [initial["epoch"], second["epoch"], final["epoch"]],
        "denials": denied,
        "stale": stale["code"],
        "writes": 0,
    }


def cycle(f, num):
    task = f"restart-{num:02d}"
    before = f.sync("a")
    seen = f.call("c", "probe", task=task)
    check(
        (seen["http"], seen["total"], seen["expected"]) == (200, 36, 46),
        "wrong fixture",
    )
    opening = f.command(before, task, "open", destination="c")
    expect(f.call("a", "observe", cmd=opening, reading=seen), "OK")
    planned = f.sync("a")
    issue(f, "a", f.command(planned, task, "start", attempt="initial"))
    started = f.sync("a")
    proof = f.call("a", "evidence")
    issue(
        f, "a", f.command(started, task, "checkpoint", checkpoint=proof["checkpoint"])
    )
    original = f.sync("a")
    old = original["tasks"][task]
    check(
        old["kernel"] == "codex" and old["checkpoint"] == proof["checkpoint"],
        "bad checkpoint",
    )
    stale = f.command(original, task, "draft", change=proof["change"])
    tic = time.monotonic()
    f.kill("a")
    after = f.sync("b")
    check(
        after["epoch"] > original["epoch"] and after["tasks"] == original["tasks"],
        "work lost after exit",
    )
    retry = f.command(after, task, "start", attempt="resume")
    denied = issue(f, "b", dict(retry, input="wrong"), "MISSING_INPUT")
    issue(f, "b", retry)
    ms = round((time.monotonic() - tic) * 1000)
    resumed = f.sync("b")
    check(
        resumed["tasks"][task]["checkpoint"] == old["checkpoint"]
        and resumed["tasks"][task]["kernel"] == "phuket",
        "lost evidence",
    )
    f.spawn("a")
    rejoined = f.sync("b")
    check(
        resumed["tasks"][task] == rejoined["tasks"][task],
        "stale core preempted active work",
    )
    answer = issue(f, "a", stale, "STALE_EPOCH")
    issue(f, "c", f.command(rejoined, task, "cancel"))
    final = f.sync("a")
    check(
        final["tasks"][task]["phase"] == "cancelled"
        and not final["tasks"][task].get("effect")
        and not final["tasks"][task].get("receipt"),
        "unexpected effect",
    )
    check(
        f.call("c", "probe", task=task)["writes"] == 0,
        "target changed after cancellation",
    )
    events = [e for e in final["events"] if e.get("task") == task]
    check(
        [e["op"] for e in events] == ["open", "start", "checkpoint", "start", "cancel"],
        "invalid events",
    )
    record = {
        "task": task,
        "ms": ms,
        "epochs": [original["epoch"], after["epoch"], final["epoch"]],
        "checkpoint": old["checkpoint"],
        "resumed_checkpoint": final["tasks"][task]["checkpoint"],
        "before_kernel": "codex-simulated",
        "resumed_kernel": "phuket-simulated",
        "missing": denied["code"],
        "stale": answer["code"],
        "events": events,
        "writes": 0,
    }
    mark("VERIFIED", task, "ms", ms, "epochs", record["epochs"])
    return record


def save(result):
    fd = os.open(
        destination / (folder + "-result.tmp"),
        os.O_WRONLY | os.O_CREAT | os.O_EXCL,
        0o600,
    )
    with os.fdopen(fd, "w", encoding="utf-8") as out:
        json.dump(result, out, indent=2, ensure_ascii=False)
        out.write("\n")
        out.flush()
        os.fsync(out.fileno())
    (destination / (folder + "-result.tmp")).replace(
        destination / (folder + "-result.json")
    )


def execute(group, cycles):
    with Field() as f:
        first = f.sync("a")
        mark("synchronized")
        if cycles:
            result = {
                "platforms": ["macOS", "Windows", "Linux"],
                "holder_order": ["a", "b"],
                "group": group,
                "samples": [],
            }
            for i in range(1, cycles + 1):
                result["samples"].append(cycle(f, i))
                result["complete"] = i == cycles
                verify_group(result)
                save(result)
        else:
            cases = []
            handoff(f, cases)
            middle = f.sync("a")
            check(middle["tasks"]["handoff"]["phase"] == "done", "incomplete")
            cases.append(negative(f))
            check_target(f, "handoff", 1)
            check_target(f, "declined", 0)
            done = f.sync("a")
            check(
                all(f.call(k, "view")["state"] == done for k in "abc"),
                "divergent after final barrier",
            )
            result = {
                "physical_hosts": 3,
                "ordered_roles": ["macOS", "Windows", "Linux"],
                "standbys": ["Windows"],
                "preference": ["a", "b"],
                "results": cases,
                "events": done["events"],
                "tasks": done["tasks"],
                "initial_epoch": first["epoch"],
                "final_epoch": done["epoch"],
                "elapsed_seconds": round(time.monotonic() - clock, 3),
                "success": True,
            }
            verify(result)
            save(result)
    mark("isolated voters stopped")


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument(
        "--profile",
        type=Path,
        required=True,
        help="private, trusted, non-secret profile",
    )
    ap.add_argument(
        "--binary", type=Path, required=True, help="local field-tagged executable"
    )
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument(
        "--control-dir",
        type=Path,
        help="optional existing SSH control sockets ctl-linux and ctl-win",
    )
    ap.add_argument("--group", type=int, required=True)
    ap.add_argument(
        "--cycles",
        type=int,
        choices=range(7),
        default=0,
        help="0 = full case, 1..6 = repeat handoff with cancellation",
    )
    args = ap.parse_args()
    os.umask(0o077)
    check(1 <= args.group <= 9999, "group must be a positive integer up to 9999")
    check(
        args.profile.stat().st_size <= 4096 and not args.profile.is_symlink(),
        "invalid profile",
    )
    binary = args.binary.resolve(strict=True)
    destination = args.out.resolve()
    destination.mkdir(mode=0o700, parents=True, exist_ok=True)
    check(not destination.stat().st_mode & 0o077, "use a private output folder")
    check(not args.profile.stat().st_mode & 0o077, "use a private profile file")
    hosts = json.loads(args.profile.read_text(encoding="utf-8"))
    controls = args.control_dir.resolve(strict=True) if args.control_dir else None
    ips = validate(hosts)
    pinned = ",".join(ips[k] for k in "abc")
    folder = "trial-" + str(args.group)
    check(
        not (destination / folder).exists()
        and not (destination / (folder + "-result.json")).exists(),
        "group already exists",
    )
    clock = time.monotonic()
    prepare_folders()
    execute(args.group, args.cycles)

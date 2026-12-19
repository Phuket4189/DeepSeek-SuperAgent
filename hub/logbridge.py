"""Single-unit journal reader. Emits a short-lived counter snapshot, never raw log lines."""

import collections
import json
import os
import re
import selectors
import subprocess
import sys
import time
from pathlib import Path

CODES = ("http5xx", "traceback", "oom", "exception", "timeout")
PATTERNS = [
    (
        "http5xx",
        re.compile(
            rb'HTTP/\d(?:\.\d)?["\s]+5\d\d\b|\bstatus(?:_code)?[=: ]+5\d\d\b', re.I
        ),
    ),
    ("traceback", re.compile(rb"Traceback \(most recent call last\)")),
    ("oom", re.compile(rb"\b(?:out of memory|oom-kill|MemoryError|oom_kill)\b", re.I)),
    ("timeout", re.compile(rb"\b(?:TimeoutError|timed out|DeadlineExceeded)\b", re.I)),
    (
        "exception",
        re.compile(
            rb"\b(?:Unhandled exception|ERROR: +Exception in|uncaught exception|panic:|FATAL:)",
            re.I,
        ),
    ),
]


def classify(line):
    return next((name for name, pattern in PATTERNS if pattern.search(line)), None)


def snapshot(ring, now):
    while ring and ring[0][0] <= now - 120:
        ring.popleft()
    counter = collections.Counter(k for _, k in ring)
    return {"ts": int(now), **{key: counter[key] for key in CODES}}


def run(unit, directory):
    if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]{0,88}", unit):
        raise ValueError()
    ring = collections.deque(maxlen=20000)
    command = [
        "/usr/bin/journalctl",
        "--no-pager",
        "--quiet",
        "--follow",
        "--lines=0",
        "--output=cat",
        # Do not match manager lifecycle messages that repeat an ExecStart description.
        "_SYSTEMD_UNIT=" + unit + ".service",
    ]
    proc = subprocess.Popen(
        command, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, bufsize=0
    )
    sel = selectors.DefaultSelector()
    sel.register(proc.stdout, selectors.EVENT_READ)
    buf = b""
    deadline = 0
    try:
        while proc.poll() is None:
            if sel.select(timeout=1):
                data = os.read(proc.stdout.fileno(), 32768)
                if not data:
                    break
                lines = (buf + data).split(b"\n")
                buf = lines.pop()[-16384:]
                for line in lines:
                    key = classify(line[:16384])
                    if key:
                        ring.append((time.time(), key))
                        deadline = min(deadline, time.monotonic() + 1)
            if time.monotonic() >= deadline:
                tmp = directory / "counts.tmp"
                tmp.write_text(
                    json.dumps(snapshot(ring, time.time())), encoding="ascii"
                )
                tmp.chmod(0o640)
                tmp.replace(directory / "counts.json")
                deadline = time.monotonic() + 10
    finally:
        sel.close()
        if proc.poll() is None:
            proc.terminate()
        proc.wait(timeout=4)
    raise SystemExit(1)


if __name__ == "__main__":
    run(sys.argv[1], Path(os.environ["RUNTIME_DIRECTORY"]))

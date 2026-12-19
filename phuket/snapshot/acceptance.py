#!/usr/bin/env python3
"""End-to-end project handoff with independent source and worker processes.
Uses only disposable Git fixtures and synthetic data. No real project inputs.
"""

import argparse
import hashlib
import json
import platform
import subprocess
import tempfile
from pathlib import Path


def check(value, message):
    if not value:
        raise RuntimeError(message)


def digest(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def replay(exe, parent, scenario, choice):
    source = parent / "source"
    worker = parent / "worker"
    project = source / "project"
    outgoing = source / "outgoing.pkt"
    incoming = worker / "result.pkt"

    def invoke(*args, refuse=False):
        result = subprocess.run(
            [exe, *args], cwd=parent, capture_output=True, timeout=60, check=False
        )
        if refuse:
            check(result.returncode != 0, "unsafe operation accepted")
            return
        if result.returncode:
            raise RuntimeError(
                args[0] + " failed: " + result.stderr.decode("utf-8", "replace")[:180]
            )
        return json.loads(result.stdout)

    generated = invoke("prepare", source, scenario)
    invoke("prepare", source, scenario, refuse=True)
    data = outgoing.read_bytes()
    check(b".env" not in data and b"excluded fixture" not in data, "exclusion leaked")
    check(
        b"orders.csv" in data and b"removed.txt" in data and b"untracked" in data,
        "missing additions, deletion or staging metadata",
    )
    index = project / ".git" / "index"
    index_hash = digest(index)
    original = project / "app" / "report.md"
    before = original.read_bytes()
    check(
        "本人随后编辑" in before.decode() and "本人随后编辑".encode() not in data,
        "later change crossed the boundary",
    )
    check(generated["payload_blocks"] == 3, "missing input")
    corrupted = parent / "invalid.pkt"
    corrupted.write_bytes(data[:-1])
    invoke(
        "work",
        parent / "incomplete",
        corrupted,
        generated["scope"],
        generated["manifest"],
        refuse=True,
    )
    check(
        not (parent / "incomplete" / "result.pkt").exists(), "partial input published"
    )
    result = invoke("work", worker, outgoing, generated["scope"], generated["manifest"])
    check(
        result["payload_blocks"] == 2 and result["correct_total"], "wrong worker delta"
    )
    check(b"Book,3,22" not in incoming.read_bytes(), "unchanged data retransmitted")
    review = invoke("inspect", source, incoming, result["manifest"])
    check(
        original.read_bytes() == before
        and not (project / "app" / "check.json").exists(),
        "premature write",
    )
    rid = review["review"]
    invoke("decide", source, "0" * 64, choice, refuse=True)
    if scenario == "conflict":
        check(
            review["state"] == "conflict" and len(review["conflicts"]) == 1,
            "overlapping edit",
        )
        invoke("decide", source, rid, "automatic", refuse=True)
        invoke("decide", source, rid, "approve", refuse=True)
    else:
        check(
            review["state"] == ("eligible" if scenario == "requested" else "review"),
            "wrong review state",
        )
        check(
            [t["check"] for t in review["checks"] if t["passed"]]
            == ["combined-report", "reconcile-source"],
            "wrong test selection",
        )
        if scenario == "discovered":
            invoke("decide", source, rid, "automatic", refuse=True)
        if choice == "edit-before-approval":
            modified = before + b"One more user edit\n"
            original.write_bytes(modified)
            invoke("decide", source, rid, "approve", refuse=True)
            check(original.read_bytes() == modified, "overwrote concurrent change")
            check(digest(index) == index_hash, "index changed")
            return {"origin": scenario, "decision": choice, "state": "stale"}
    receipt = invoke("decide", source, rid, choice)
    replayed = invoke("decide", source, rid, choice)
    check(
        receipt == replayed and receipt["index_intact"] and receipt["kept_user_edit"],
        "duplicate effect",
    )
    check(
        digest(index) == index_hash and not (project / "removed.txt").exists(),
        "index or deletion lost",
    )
    check(
        (project / ".env").read_bytes() == b"synthetic excluded fixture\n",
        "private file altered",
    )
    if choice == "reject":
        check(
            receipt["state"] == "rejected"
            and receipt["receipt"]["completed_files"] == 0
            and original.read_bytes() == before
            and not (project / "app" / "check.json").exists(),
            "rejection altered project",
        )
    else:
        check(
            receipt["state"] == "applied"
            and receipt["receipt"]["completed_files"] == 2,
            "approval did not produce two files",
        )
        check(
            original.read_bytes() == (source / "preview.md").read_bytes()
            and receipt["correct_total"],
            "approved candidate not delivered",
        )
        check(
            json.loads((project / "app" / "check.json").read_text())
            == {"rows": 3, "amount": 46, "quantity": 9},
            "independent order check failed",
        )
    return {
        "origin": scenario,
        "decision": choice,
        "state": receipt["state"],
        "outgoing_bytes": generated["payload_bytes"],
        "changed_bytes": result["payload_bytes"],
    }


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("binary", type=Path)
    args = p.parse_args()
    results = []
    for case, action in [
        ("requested", "automatic"),
        ("discovered", "approve"),
        ("discovered", "reject"),
        ("conflict", "reject"),
        ("discovered", "edit-before-approval"),
    ]:
        with tempfile.TemporaryDirectory(prefix="phuket-source-") as temp:
            results.append(replay(args.binary.resolve(), Path(temp), case, action))
    print(
        json.dumps(
            {
                "success": True,
                "physical_hosts": 1,
                "platform": platform.system(),
                "scenarios": results,
            },
            indent=2,
        )
    )


if __name__ == "__main__":
    main()

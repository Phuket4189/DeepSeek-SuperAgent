#!/usr/bin/env python3
"""Compare independent CLI views for the isolated three-computer rehearsal.

Input is a private JSON object keyed by Mac, Windows and Linux. Each node has
"id", "os" and "views", the latter containing JSON from "phuket-mesh show"
for the same 12 synthetic jobs. No device address or private key is needed.
"""

import argparse
import hashlib
import json
import re
from pathlib import Path
from statistics import median

SYSTEMS = {"Mac": "darwin", "Windows": "windows", "Linux": "linux"}
SAMPLE = Path(__file__).resolve().parents[1] / "examples" / "orders.csv"
IDENTITY = re.compile(r"[0-9a-f]{64}")


def check(value, issue):
    if not value:
        raise ValueError(issue)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def compare(nodes):
    check(set(nodes) == set(SYSTEMS), "three named machines required")
    jobs = {}
    identities = {}
    for label, node in nodes.items():
        identifier = node["id"]
        check(
            IDENTITY.fullmatch(identifier) and identifier not in identities,
            "duplicate identity",
        )
        check(node["os"] == SYSTEMS[label], "unexpected native system")
        identities[identifier] = label
        rows = node["views"]
        check(len(rows) == 12, "view count")
        jobs[label] = {v["task"]: v for v in rows}
        check(len(jobs[label]) == 12, "duplicate job")
    check(jobs["Mac"] == jobs["Windows"] == jobs["Linux"], "different task views")
    sample = SAMPLE.read_bytes()
    expected = {(k, p) for k in SYSTEMS for p in ("Auto", *SYSTEMS)}
    output = []
    for v in sorted(jobs["Mac"].values(), key=lambda t: t["created_ms"]):
        origin = identities[v["origin"]]
        actor = identities[v["executor"]]
        platform = v.get("target_os", "")
        mode = next((k for k, x in SYSTEMS.items() if x == platform), "Auto")
        check((origin, mode) in expected, "duplicate matrix entry")
        expected.remove((origin, mode))
        check(
            v["goal"] == origin + "-" + mode and v["state"] == "ready", "invalid task"
        )
        check(
            bool(re.fullmatch("[a-f0-9]{32}", v["task"]))
            and bool(re.fullmatch("[a-f0-9]{32}", v["attempt"])),
            "missing stable ID",
        )
        check(
            v["input_sha256"] == digest(sample) and v["size"] == len(sample),
            "incorrect input",
        )
        check(v["filename"] == "orders.csv", "fixture name changed")
        report = v["report"]
        check(
            digest(report.encode()) == v["digest"]
            and report.endswith("SHA-256 `" + v["input_sha256"] + "`\n"),
            "unverified report",
        )
        if mode == "Auto":
            check(
                not platform and v["tool"] == "analyze" and v.get("prefer_other"),
                "auto policy",
            )
            check(
                "| 数量 | 3 | 0 | 9 |" in report and "| 金额 | 3 | 0 | 46 |" in report,
                "incorrect totals",
            )
        else:
            check(
                v["tool"] == "hash" and SYSTEMS[actor] == platform,
                "required OS not respected",
            )
        candidates = v["candidates"]
        check(
            len(candidates) == 3
            and {c["device"] for c in candidates} == set(identities),
            "unexpected audience",
        )
        eligible = [c for c in candidates if c.get("eligible")]
        check(
            eligible and all(c.get("reason") for c in candidates),
            "missing decision reasons",
        )
        winner = min(eligible, key=lambda c: (-c.get("score", 0), c["device"]))
        check(winner["device"] == v["executor"], "lower ranked executor")
        if mode == "Auto" and any(c["device"] != v["origin"] for c in eligible):
            check(actor != origin, "eligible remote not preferred")
        if platform:
            check(
                all(SYSTEMS[identities[c["device"]]] == platform for c in eligible),
                "wrong platform eligible",
            )
        history = v["history"]
        states = [event["state"] for event in history]
        check(
            [e["revision"] for e in history] == list(range(1, v["revision"] + 1)),
            "timeline gap",
        )
        check(
            states[0] == "queued"
            and states[-3:] == ["offered", "running", "ready"]
            and states.count("ready") == 1,
            "unaccepted or duplicate completion",
        )
        duration = v["updated_ms"] - v["created_ms"]
        check(
            0 <= duration
            and v["updated_ms"] == history[-1]["at_ms"]
            and v["created_ms"] == history[0]["at_ms"],
            "inconsistent coordinator time",
        )
        output.append(
            {
                "from": origin,
                "requested": mode,
                "executed_on": actor,
                "coordinator_ms": duration,
                "report_sha256": v["digest"],
                "attempts": states.count("offered"),
                "events": states,
                "score": winner.get("score", 0),
            }
        )
    check(not expected, "matrix incomplete")
    check(len({v["attempt"] for v in jobs["Mac"].values()}) == 12, "attempt ID reused")
    return {
        "verified": True,
        "physical_systems": list(SYSTEMS),
        "jobs": len(output),
        "matching_views": 3 * len(output),
        "cross_device": sum(r["from"] != r["executed_on"] for r in output),
        "auto_remote": sum(
            r["from"] != r["executed_on"] and r["requested"] == "Auto" for r in output
        ),
        "median_coordinator_ms": median(r["coordinator_ms"] for r in output),
        "input_sha256": digest(sample),
        "results": output,
    }


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("snapshots", type=Path)
    args = p.parse_args()
    print(
        json.dumps(
            compare(json.loads(args.snapshots.read_text(encoding="utf-8"))), indent=2
        )
    )


if __name__ == "__main__":
    main()

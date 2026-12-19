"""Verify one opt-in M0 private-network trial. Does not contact any device."""

import argparse
import json
from pathlib import Path

from verify import SCENARIOS, digest, need


def verify(data):
    need(data["success"] is True and data["physical_hosts"] == 3, "incomplete run")
    need(
        data["ordered_roles"] == ["macOS", "Windows", "Linux"]
        and data["preference"] == ["a", "b"],
        "role mapping",
    )
    cases = {v["case"]: v for v in data["results"]}
    need(
        len(data["results"]) == 3
        and set(cases)
        == {"core-kill-and-fallback", "review-survives-takeover", "real-partition"},
        "case list",
    )
    for name in ("core-kill-and-fallback", "review-survives-takeover"):
        for k, v in SCENARIOS[name].items():
            need(
                type(cases[name][k]) is type(v) and cases[name][k] == v,
                "test observation " + k,
            )
    elapsed = cases["core-kill-and-fallback"]["takeover_ms"]
    need(type(elapsed) is int and elapsed > 0, "elapsed time")
    split = cases["real-partition"]
    epochs = split["epochs"]
    need(
        len(epochs) == 3
        and 0
        < data["initial_epoch"]
        < epochs[0]
        < epochs[1]
        < epochs[2]
        == data["final_epoch"],
        "term sequence",
    )
    need(
        len(split["denials"]) == 3
        and all(v in ("NO_LEADER", "UNCONFIRMED") for v in split["denials"]),
        "partition",
    )
    need(split["stale"] == "STALE_EPOCH" and split["writes"] == 0, "stale dispatch")
    tasks = data["tasks"]
    need(set(tasks) == {"handoff", "declined"}, "unauthorized task")
    log = data["events"]
    index = term = 0
    for event in log:
        need(
            event["index"] > index and event["actor"] in ("a", "b", "c"),
            "out-of-order event",
        )
        if event["op"] == "promote":
            term += 1
        else:
            need(event["task"] in tasks, "effect during partition")
        need(term == event["epoch"], "uncommitted epoch")
        index = event["index"]
    need(term == data["final_epoch"], "unconfirmed final state")
    for name, v in tasks.items():
        changes = [e for e in log if e.get("task") == name]
        approved = name == "handoff"
        ops = ["open", "start", "checkpoint"] + (
            ["start", "draft", "approve", "claim", "receipt"]
            if approved
            else ["draft", "reject"]
        )
        need(
            [e["op"] for e in changes] == ops and len(changes) == v["revision"],
            "unverified history",
        )
        need(
            v["phase"] == changes[-1]["phase"] == ("done" if approved else "rejected"),
            "outcome",
        )
        need(v["destination"] == v["decided_by"] == "c" and v["id"] == name, "target")
        need(
            changes[2]["actor"] == "a" and changes[2]["epoch"] < changes[-1]["epoch"],
            "lost handoff",
        )
        review = digest(
            "review",
            "isolated-orders",
            name,
            "c",
            v["input"],
            v["change"],
            v["checkpoint"],
        )
        need(v["review"] == review, "approval binding")
        if approved:
            need(
                changes[3]["actor"] == "b"
                and v["kernel"] == "phuket"
                and changes[3]["epoch"] > changes[2]["epoch"],
                "new holder",
            )
            need(
                v["effect"] == digest("write", review)
                and v["receipt"]
                == digest(name, v["effect"], digest("fixture.v1", "all-rows", "2")),
                "receipt",
            )
        else:
            need(not v.get("effect") and not v.get("receipt"), "rejection ignored")
    return {
        "takeover_ms": elapsed,
        "partition_epochs": epochs,
        "writes": 1,
        "rejected_writes": 0,
        "partition_writes": 0,
        "denied": 3,
        "stale_dispatch_rejected": True,
    }


def verify_group(group):
    need(group["platforms"] == ["macOS", "Windows", "Linux"], "systems")
    need(group["holder_order"] == ["a", "b"], "candidate order")
    need(type(group["group"]) is int and group["group"] >= 1, "group number")
    need(type(group["complete"]) is bool, "completion signal")
    samples = group["samples"]
    need(1 <= len(samples) <= 6, "trial size")
    times = []
    last = 0
    last_commit = 0
    for i, s in enumerate(samples, 1):
        name = f"restart-{i:02d}"
        need(s["task"] == name, "schedule sequence")
        a, b, c = s["epochs"]
        need(0 < a < b < c and (not last or last <= a), "order of holder changes")
        last = c
        need(
            s["missing"] == "MISSING_INPUT" and s["stale"] == "STALE_EPOCH",
            "authentication of old work",
        )
        need(s["writes"] == 0, "cancelled work changed target")
        need(
            s["checkpoint"] == s["resumed_checkpoint"]
            and len(s["checkpoint"]) == 64
            and all(ch in "0123456789abcdef" for ch in s["checkpoint"]),
            "checkpoint",
        )
        need(
            s["before_kernel"] == "codex-simulated"
            and s["resumed_kernel"] == "phuket-simulated",
            "simulated fallback",
        )
        events = s["events"]
        need(len(events) == 5, "length of recovery history")
        need(
            [x["op"] for x in events]
            == ["open", "start", "checkpoint", "start", "cancel"],
            "operations",
        )
        need([x["actor"] for x in events] == list("aaabc"), "actors")
        need([x["epoch"] for x in events] == [a, a, a, b, b], "terms")
        need(
            [x["phase"] for x in events]
            == ["planned", "working", "working", "working", "cancelled"],
            "invalid state transition",
        )
        indices = [x["index"] for x in events]
        need(
            sorted(set(indices)) == indices
            and all(type(x) is int for x in indices)
            and indices[0] > last_commit
            and all(x.get("task") == name for x in events),
            "order of commitments",
        )
        last_commit = indices[-1]
        need(type(s["ms"]) is int and s["ms"] > 0, "elapsed time")
        times.append(s["ms"])
    return times


def series(groups):
    import math
    import statistics

    need(groups and len({g["group"] for g in groups}) == len(groups), "repeated group")
    ms = sorted(value for group in groups for value in verify_group(group))
    return {
        "verified": len(ms),
        "incomplete_groups": [g["group"] for g in groups if not g["complete"]],
        "median_ms": statistics.median(ms),
        "p95_ms": ms[math.ceil(0.95 * len(ms)) - 1],
        "min_ms": ms[0],
        "max_ms": ms[-1],
        "over_30s": sum(v > 30000 for v in ms),
    }


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("evidence", type=Path, nargs="+")
    entries = [
        json.loads(p.read_text(encoding="utf-8")) for p in parser.parse_args().evidence
    ]
    if len(entries) == 1 and "results" in entries[0]:
        result = verify(entries[0])
    else:
        result = series(entries)
    print(json.dumps(result, indent=2))

"""Independently verify saved M0 outcomes. A printed PASS is not sufficient evidence."""

import argparse
import copy
import hashlib
import json
import math
import statistics
from pathlib import Path

SCENARIOS = {
    "single-restart": {"tasks": 1, "replay": True},
    "two-voters-split": {"accepted": 0, "required": 2},
    "priority-and-partition": {
        "priority": ["b", "a"],
        "holders": ["b", "a", "b"],
        "isolated_writes": 0,
    },
    "review-survives-takeover": {"decision": "rejected", "writes": 0},
    "core-kill-and-fallback": {
        "holders": ["a", "b", "a"],
        "http": 200,
        "before": 36,
        "expected": 46,
        "after": 46,
        "checks_before": 1,
        "checks_after": 5,
        "writes": 1,
        "from_kernel": "codex-simulated",
        "to_kernel": "phuket-simulated",
        "reused_checkpoint": True,
    },
    "ack-lost-and-core-killed": {"approvals": 1, "claims": 1, "writes": 1, "receipts": 1},
    "cancel-before-write": {"writes": 0},
    "before_claim": {
        "exit_code": 71,
        "committed_at_crash": "approved",
        "writes": 1,
        "outcome": "done",
    },
    "after_claim": {
        "exit_code": 72,
        "committed_at_crash": "claimed",
        "writes": 0,
        "outcome": "unknown",
    },
    "after_write": {
        "exit_code": 73,
        "committed_at_crash": "claimed",
        "writes": 1,
        "outcome": "done",
    },
    "after_ack": {"exit_code": 74, "committed_at_crash": "done", "writes": 1, "outcome": "done"},
    "user-edited-after-review": {"writes": 0},
}
PHASES = {
    "handoff": "done",
    "compound": "done",
    "declined": "rejected",
    "withdrawn": "cancelled",
    "changed": "conflict",
    "case-before_claim": "done",
    "case-after_claim": "unknown",
    "case-after_write": "done",
    "case-after_ack": "done",
}


def need(condition, why):
    if not condition:
        raise ValueError(why)


def digest(*parts):
    return hashlib.sha256(json.dumps(parts, separators=(",", ":")).encode()).hexdigest()


def verify_trial(t):
    need(t["version"] == 1, "unsupported report version")
    cases = {item["case"]: item for item in t["cases"]}
    need(len(t["cases"]) == len(SCENARIOS) and cases.keys() == SCENARIOS.keys(), "case list")
    for case, expected in SCENARIOS.items():
        for key, value in expected.items():
            actual = cases[case][key]
            need(type(actual) is type(value) and actual == value, f"{case}.{key}")
    epochs = cases["priority-and-partition"]["epochs"]
    need(len(epochs) == 3 and 0 < epochs[0] < epochs[1] < epochs[2], "invalid failover order")
    need(t["tasks"].keys() == PHASES.keys(), "task list")
    events = t["events"]
    previous = epoch = 0
    for e in events:
        need(e["index"] > previous, "commit order")
        if e["op"] == "promote":
            epoch += 1
        else:
            need(e["task"] in PHASES, "unmapped task")
        need(e["epoch"] == epoch, "stale event")
        previous = e["index"]
    unique = set()
    for name, end in PHASES.items():
        item = t["tasks"][name]
        ops = [e for e in events if e.get("task") == name]
        required = (
            ["open", "start", "checkpoint"] + (["start"] if name == "handoff" else []) + ["draft"]
        )
        if end == "rejected":
            required += ["reject"]
        elif end == "cancelled":
            required += ["approve", "cancel"]
        else:
            required += ["approve", "claim", "receipt" if end == "done" else end]
        need([e["op"] for e in ops] == required, f"{name}: operation history")
        need(
            item["revision"] == len(ops)
            and item["id"] == name
            and item["phase"] == ops[-1]["phase"] == end,
            f"{name}: final state",
        )
        need(
            item["destination"] == "c" and item["decided_by"] == "c",
            f"{name}: wrong target or reviewer",
        )
        if name == "handoff":
            need(
                item["kernel"] == "phuket"
                and ops[2]["actor"] == "a"
                and ops[3]["actor"] == "b"
                and ops[2]["epoch"] < ops[3]["epoch"],
                "handoff proof",
            )
        if name == "compound":
            need(ops[-2]["epoch"] < ops[-1]["epoch"], "no takeover before receipt recovery")
        review = digest(
            "review",
            "isolated-orders",
            name,
            "c",
            item["input"],
            item["change"],
            item["checkpoint"],
        )
        need(item["review"] == review, f"{name}: review binding")
        if end != "rejected":
            need(
                item["effect"] == digest("write", review) and item["effect"] not in unique,
                f"{name}: effect binding",
            )
            unique.add(item["effect"])
        else:
            need(not item.get("effect"), "rejected work got a grant")
        if end == "done":
            version = digest("fixture.v1", "all-rows", "2")
            need(
                item["receipt"] == digest(name, item["effect"], version), f"{name}: invalid receipt"
            )
        else:
            need(not item.get("receipt"), f"{name}: false delivery")
    latency = cases["core-kill-and-fallback"]["takeover_ms"]
    need(type(latency) is int and latency > 0, "invalid duration")
    return latency


def verify(report):
    trials = report["trials"] if "trials" in report else [report]
    need(1 <= len(trials) <= 100, "invalid sample count")
    times = sorted(verify_trial(t) for t in trials)
    metrics = {
        "rounds": len(trials),
        "checks": len(trials) * len(SCENARIOS),
        "takeover_ms": {
            "min": times[0],
            "median": statistics.median(times),
            "p95": times[math.ceil(len(times) * 0.95) - 1],
            "max": times[-1],
        },
    }
    if "trials" in report:
        need(all(report[key] == value for key, value in metrics.items()), "statistics disagree")
    return metrics


def negative_tests(t):
    """Prove the verifier rejects a missing case, duplicated action and a fabricated receipt."""
    for kind in ("case", "write", "receipt", "approval", "duplicate", "epoch"):
        broken = copy.deepcopy(t)
        match kind:
            case "case":
                broken["cases"].pop()
            case "write":
                next(c for c in broken["cases"] if c["case"] == "after_write")["writes"] = 2
            case "receipt":
                broken["tasks"]["compound"]["receipt"] = "tampered"
            case "approval":
                broken["tasks"]["handoff"]["change"] = "substituted"
            case "duplicate":
                broken["events"].append(broken["events"][-1])
            case "epoch":
                broken["events"][-1]["epoch"] += 1
        try:
            verify_trial(broken)
        except ValueError:
            continue
        raise ValueError("unexpected acceptance: " + kind)


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("reports", type=Path, nargs="+")
    for path in p.parse_args().reports:
        report = json.loads(path.read_bytes())
        result = verify(report)
        negative_tests(report["trials"][0] if "trials" in report else report)
        print(f"{path.name} OK {json.dumps(result)} + 6 negative checks")

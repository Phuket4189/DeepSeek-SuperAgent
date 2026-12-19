"""Black-box M0 lab. Nodes and faults are real local processes, the order target and people are synthetic."""

import argparse
import json
import math
import os
import statistics
import subprocess
import sys
import tempfile
import time
from pathlib import Path

from fleet import Fleet, check, expect
from verify import negative_tests, verify

FAULTS = {"before_claim": 71, "after_claim": 72, "after_write": 73, "after_ack": 74}


def record(results, name, **data):
    results.append({"case": name, **data})
    print(f"PASS {name}: {json.dumps(data, ensure_ascii=False)}", file=sys.stderr, flush=True)


def issue(f, name, cmd, *codes):
    return expect(f.call(name, "commit", cmd=cmd), *(codes or ["OK"]))


def detect(f, task, target="c"):
    reading = f.call(target, "probe", task=task)
    check(
        (reading["http"], reading["total"], reading["expected"]) == (200, 36, 46),
        "synthetic service failed to reproduce the silent regression",
    )
    state = f.sync()
    cmd = f.command(state, task, "open", destination=target)
    expect(f.call(state["core"], "observe", cmd=cmd, reading=reading), "OK")
    return cmd, reading


def prepare(f, task, *, stop_after_check=False):
    detect(f, task)
    s = f.sync()
    active = s["core"]
    start = f.command(s, task, "start", attempt="attempt-1")
    issue(f, active, start)
    proof = f.call(active, "evidence")
    check((proof["before"], proof["after"], proof["cases"]) == (1, 5, 5), "candidate checks")
    cmd = f.command(f.sync(), task, "checkpoint", checkpoint=proof["checkpoint"])
    issue(f, active, cmd)
    if not stop_after_check:
        draft(f, task)


def draft(f, task):
    s = f.sync()
    proof = f.call(s["core"], "evidence")
    cmd = f.command(s, task, "draft", change=proof["change"])
    issue(f, s["core"], cmd)
    check(f.sync()["tasks"][task]["phase"] == "review", "no review")


def decide(f, task, decision="approve"):
    cmd = f.command(f.sync(), task, decision)
    issue(f, "c", cmd)
    check(issue(f, "c", cmd)["replay"], "decision replay not acknowledged")
    return f.sync()["tasks"][task]


def publish(f, task, fault=""):
    cmd = f.command(f.sync(), task, "claim")
    return f.call("c", "deliver", cmd=cmd, fault=fault, crash=FAULTS.get(fault, 0))


def check_target(f, task, writes):
    view = f.call("c", "probe", task=task)
    check(view["http"] == 200 and view["writes"] == writes, f"{task}: wrong write count")
    check(view["total"] == (46 if writes else 36), f"{task}: wrong total")
    state = f.sync()["tasks"][task]
    if writes:
        check(
            state["phase"] == "done"
            and state["receipt"] == view["receipt"]
            and state["effect"] == view["effect"],
            "unverified completion",
        )
    else:
        check("receipt" not in state and "receipt" not in view, "unearned receipt")
    return view


def single(binary, results):
    with Fleet(binary, "a", "a") as f:
        s = f.sync("a")
        cmd, reading = detect(f, "snapshot", "a")
        expect(f.call("a", "snapshot"), "OK")
        f.kill("a")
        f.spawn("a")
        restored = f.sync("a")
        rep = expect(f.call("a", "observe", cmd=cmd, reading=reading), "OK")
        check(
            rep.get("replay") and restored["epoch"] == s["epoch"] and len(restored["tasks"]) == 1,
            "restart replay mismatch",
        )
        record(results, "single-restart", tasks=1, replay=True)


def two(binary, results):
    with Fleet(binary, "ab", "ab") as f:
        s = f.sync("a")
        f.isolate("a")
        f.until("two-partition", lambda vs: all(not v["leader"] for v in vs.values()))
        for n in "ab":
            issue(f, n, f.command(s, "denied", "start"), "NO_LEADER", "UNCONFIRMED")
        f.isolate("a", False)
        check(f.sync("a") == s, "two voters admitted a minority write")
        record(results, "two-voters-split", accepted=0, required=2)


def partition(binary, results):
    with Fleet(binary, priority="ba") as f:
        s = f.sync("b")
        reading = f.call("c", "probe", task="split")
        stale = f.command(s, "split", "open", destination="c")
        f.isolate("b")
        current = f.sync("a")
        check(current["epoch"] > s["epoch"], "no new term")
        f.until("old minority", lambda vs: not vs["b"]["leader"])
        expect(f.call("b", "observe", cmd=stale, reading=reading), "NO_LEADER", "UNCONFIRMED")
        f.isolate("a")
        f.until("three-way partition", lambda vs: all(not v["leader"] for v in vs.values()))
        for voter in "abc":
            cmd = f.command(current, "split", "open", destination="c")
            expect(f.call(voter, "observe", cmd=cmd, reading=reading), "NO_LEADER", "UNCONFIRMED")
        for voter in "ab":
            f.isolate(voter, False)
        recovered = f.sync("b")
        expect(f.call("b", "observe", cmd=stale, reading=reading), "STALE_EPOCH")
        check(not recovered["tasks"] and recovered["epoch"] > current["epoch"], "stale write")
        record(
            results,
            "priority-and-partition",
            priority=["b", "a"],
            holders=["b", "a", "b"],
            epochs=[s["epoch"], current["epoch"], recovered["epoch"]],
            isolated_writes=0,
        )


def handoff(f, results):
    initial = f.sync("a")
    prepare(f, "declined")
    prepare(f, "handoff", stop_after_check=True)
    before = f.sync()
    waiting = before["tasks"]["declined"]
    old = before["tasks"]["handoff"]
    check(old["kernel"] == "codex" and "checkpoint" in old, "expected simulated external kernel")
    check_target(f, "declined", 0)
    expect(publish(f, "declined"), "NOT_APPROVED")
    start = time.monotonic()
    f.kill("a")
    after = f.sync("b")
    check(after["epoch"] > initial["epoch"] and after["tasks"] == before["tasks"], "lost work")
    retry = f.command(after, "handoff", "start", attempt="attempt-2")
    issue(f, "b", dict(retry, input="absent"), "MISSING_INPUT")
    issue(f, "b", retry)
    latency = int((time.monotonic() - start) * 1000)
    new = f.sync()["tasks"]["handoff"]
    check(
        new["kernel"] == "phuket" and old["checkpoint"] == new["checkpoint"],
        "kernel fallback lost checkpoint",
    )
    check(f.sync()["tasks"]["declined"] == waiting, "review did not survive takeover")
    issue(f, "b", f.command(f.sync(), "declined", "approve"), "NOT_REVIEWER")
    denied = decide(f, "declined", "reject")
    check(denied["phase"] == "rejected", "rejection ignored")
    expect(publish(f, "declined"), "NOT_APPROVED")
    check_target(f, "declined", 0)
    record(results, "review-survives-takeover", decision="rejected", writes=0)
    draft(f, "handoff")
    issue(f, "c", f.command(f.sync(), "handoff", "approve", change="different"), "REVIEW_STALE")
    check_target(f, "handoff", 0)
    decide(f, "handoff")
    expect(publish(f, "handoff"), "OK")
    view = check_target(f, "handoff", 1)
    no_repeat = f.command(f.sync(), "healthy", "open", destination="c")
    expect(f.call("b", "observe", cmd=no_repeat, reading=view), "NO_INCIDENT")
    f.spawn("a")
    final = f.sync("a")
    check(final["epoch"] > after["epoch"], "rejoined holder lacks new authority")
    check_target(f, "handoff", 1)
    record(
        results,
        "core-kill-and-fallback",
        holders=["a", "b", "a"],
        takeover_ms=latency,
        from_kernel="codex-simulated",
        to_kernel="phuket-simulated",
        reused_checkpoint=True,
        expected=46,
        before=36,
        after=view["total"],
        checks_before=1,
        checks_after=5,
        writes=view["writes"],
        http=view["http"],
    )


def lost_response(f, fault, results):
    task = "case-" + fault
    prepare(f, task)
    decision = decide(f, task)
    expect(publish(f, task, fault), "CRASH")
    f.kill("c")
    offline = f.sync("a")
    phase = offline["tasks"][task]["phase"]
    check(
        phase
        == {
            "before_claim": "approved",
            "after_claim": "claimed",
            "after_write": "claimed",
            "after_ack": "done",
        }[fault],
        f"crash boundary moved: {fault} became {phase}",
    )
    f.spawn("c")
    check(f.sync("a")["tasks"][task]["effect"] == decision["effect"], "action ID changed")
    if fault == "before_claim":
        expect(publish(f, task), "OK")
    elif fault == "after_claim":
        expect(f.call("c", "reconcile", task=task), "EFFECT_UNKNOWN")
        check(f.sync()["tasks"][task]["phase"] == "unknown", "must wait for evidence")
    elif fault == "after_write":
        expect(f.call("c", "reconcile", task=task), "OK")
    else:
        expect(f.call("c", "reconcile", task=task), "ALREADY_DONE")
    expect(publish(f, task), "NOT_APPROVED")
    final = check_target(f, task, int(fault != "after_claim"))
    record(
        results,
        fault,
        exit_code=FAULTS[fault],
        committed_at_crash=phase,
        writes=final["writes"],
        outcome=f.sync()["tasks"][task]["phase"],
    )


def changed(f, results):
    prepare(f, "changed")
    decide(f, "changed")
    expect(f.call("c", "edit", task="changed"), "OK")
    expect(publish(f, "changed"), "TARGET_CHANGED")
    check_target(f, "changed", 0)
    check(f.sync()["tasks"]["changed"]["phase"] == "conflict", "edit is a known conflict")
    record(results, "user-edited-after-review", writes=0)


def cancelled(f, results):
    prepare(f, "withdrawn")
    decide(f, "withdrawn")
    claim = f.command(f.sync(), "withdrawn", "claim")
    issue(f, "c", f.command(f.sync(), "withdrawn", "cancel"))
    current = f.sync()
    expect(f.call("c", "deliver", cmd=claim), "NOT_APPROVED")
    check(current["tasks"]["withdrawn"]["phase"] == "cancelled", "late claim after cancellation")
    check_target(f, "withdrawn", 0)
    record(results, "cancel-before-write", writes=0)


def receipt_across_core_change(f, results):
    """Lose the recipient response AND the primary before reconciliation."""
    task = "compound"
    prepare(f, task)
    approved = decide(f, task)
    expect(publish(f, task, "after_write"), "CRASH")
    f.kill("c")
    first = f.sync("a")
    check(first["tasks"][task]["phase"] == "claimed", "missing claim")
    # Never assume the two survivors can both be stopped without losing quorum.
    f.spawn("c")
    f.sync("a")
    f.kill("a")
    other = f.sync("b")
    check(other["tasks"][task]["effect"] == approved["effect"], "new effect after failover")
    expect(publish(f, task), "NOT_APPROVED")
    expect(f.call("c", "reconcile", task=task), "OK")
    check_target(f, task, 1)
    f.spawn("a")
    s = f.sync("a")
    events = [ev["op"] for ev in s["events"] if ev.get("task") == task]
    for action in ("approve", "claim", "receipt"):
        check(events.count(action) == 1, f"unexpected {action} count")
    record(results, "ack-lost-and-core-killed", approvals=1, claims=1, writes=1, receipts=1)


def run(binary):
    results = []
    single(binary, results)
    two(binary, results)
    partition(binary, results)
    with Fleet(binary) as f:
        handoff(f, results)
        receipt_across_core_change(f, results)
        cancelled(f, results)
        for fault in FAULTS:
            lost_response(f, fault, results)
        changed(f, results)
        s = f.sync("a")
        history = s["events"]
        indices = [x["index"] for x in history]
        check(indices == sorted(set(indices)), "duplicate committed event")
        check(len([x for x in history if x["op"] == "claim"]) == 7, "duplicate claim")
        check(len([x for x in history if x["op"] == "receipt"]) == 5, "duplicate receipt")
        for t in s["tasks"].values():
            check(
                t["phase"] in ("done", "rejected", "unknown", "conflict", "cancelled"),
                "unaccounted task",
            )
    return {
        "version": 1,
        "scope": "single-host loopback, separate Raft processes and data directories",
        "simulated": ["user decisions", "orders backend", "kernel work", "node roles"],
        "real": [
            "TLS links",
            "Raft commit",
            "process exits",
            "network isolation",
            "durable target receipts",
        ],
        "cases": results,
        "events": history,
        "tasks": s["tasks"],
    }


def series(binary, count):
    """Nearest-rank p95. Fail fast; never drop an unsuccessful run."""
    trials = []
    for seq in range(1, count + 1):
        print(f"Trial {seq}/{count}", file=sys.stderr, flush=True)
        trials.append(run(binary))
    times = sorted(
        next(c["takeover_ms"] for c in t["cases"] if c["case"] == "core-kill-and-fallback")
        for t in trials
    )
    return {
        "rounds": count,
        "checks": sum(len(t["cases"]) for t in trials),
        "takeover_ms": {
            "min": min(times),
            "median": statistics.median(times),
            "p95": times[math.ceil(count * 0.95) - 1],
            "max": max(times),
        },
        "trials": trials,
    }


if __name__ == "__main__":
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("binary", type=Path, nargs="?", help="existing local M0 test binary")
    p.add_argument("--rounds", type=int, default=1, help="number of fresh runs (1–100)")
    args = p.parse_args()
    if not 1 <= args.rounds <= 100:
        p.error("--rounds must be between 1 and 100")
    with tempfile.TemporaryDirectory(prefix="phuket-build-") as tmp:
        binary = args.binary or Path(tmp) / ("m0peer.exe" if os.name == "nt" else "m0peer")
        if not args.binary:
            subprocess.run(
                [
                    os.environ.get("GO", "go"),
                    "-C",
                    str(Path(__file__).resolve().parent),
                    "build",
                    "-trimpath",
                    "-buildvcs=false",
                    "-o",
                    str(binary),
                    "./cmd/m0peer",
                ],
                check=True,
                timeout=300,
            )
        report = run(binary) if args.rounds == 1 else series(binary, args.rounds)
        verify(report)
        negative_tests(report["trials"][0] if "trials" in report else report)
        print(json.dumps(report, ensure_ascii=False, indent=2))

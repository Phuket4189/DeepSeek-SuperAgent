"""Build a self-contained, read-only review of already verified M0 runs."""

import argparse
import json
from pathlib import Path

from verify import SCENARIOS, need, negative_tests, verify


def read(path):
    return json.loads(path.read_bytes())


def summarize(path):
    report = read(path)
    result = verify(report)
    trials = report.get("trials", [report])
    negative_tests(trials[0])
    runs = []
    for trial in trials:
        cases = {c["case"]: c for c in trial["cases"]}
        events = []
        for item in trial["events"]:
            # Whitelist event fields. No paths, credentials, raw model data or file bodies.
            events.append(
                [item["index"], item["epoch"], item["actor"], item["op"], item.get("task")]
            )
        runs.append(
            {
                "ms": cases["core-kill-and-fallback"]["takeover_ms"],
                "events": events,
            }
        )
    return {**result, "runs": runs}


def kernel_summary(path):
    programs = read(path)
    need(
        {p["name"] for p in programs} == {"codex", "claude", "pi", "dsh"} and len(programs) == 4,
        "expected one observation for each kernel",
    )
    keys = ("name", "version", "restriction", "tool_count", "protocol")
    for p in programs:
        need(
            all(
                p.get(k) is True
                for k in ("handshake", "output", "os_pause", "cancel", "cancel_disconnected")
            )
            and "error" not in p
            and p["local_requests"] >= 2,
            "incomplete CLI test",
        )
        need(p["restriction"] in ("no_tools_advertised", "readOnly"), "tool policy")
    return [{k: p[k] for k in keys} for p in programs]


def generate(sources, kernels=None):
    payload = {
        "systems": {name: summarize(path) for name, path in sources.items() if path},
        "cases": list(SCENARIOS),
        "kernels": kernel_summary(kernels) if kernels else [],
    }
    need(bool(payload["systems"]), "supply at least one completed report")
    data = json.dumps(payload, ensure_ascii=True, separators=(",", ":")).replace("<", r"\u003c")
    template = Path(__file__).with_name("report.html").read_text(encoding="utf-8")
    need(template.count("__REPORT_DATA__") == 1, "broken template")
    return template.replace("__REPORT_DATA__", data)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for system in ("macos", "windows", "linux"):
        parser.add_argument(
            "--" + system, type=Path, help="JSON captured from make m0-series or m0-replay"
        )
    parser.add_argument(
        "--kernels", type=Path, help="optional successful macOS offline kernel probes"
    )
    args = parser.parse_args()
    print(
        generate({"macOS": args.macos, "Windows": args.windows, "Linux": args.linux}, args.kernels)
    )

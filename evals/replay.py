"""Offline routing regression. No network, model calls, credentials or task history."""

import argparse
import json
import sys
from pathlib import Path

here = Path(__file__).resolve().parent
args = argparse.ArgumentParser()
args.add_argument(
    "--hub",
    type=Path,
    default=here.parent / "hub",
    help="trusted local checkout's hub/ directory",
)
args.add_argument("--json", action="store_true")
opts = args.parse_args()
sys.path.insert(0, str(opts.hub.resolve(strict=True)))
import routing

if (opts.hub / "plans.py").is_file():
    import plans
else:
    plans = None


def observe(case):
    text, attached = case["prompt"], case["file"]
    if plans:
        try:
            if hasattr(plans, "positive_request"):
                text = plans.positive_request(text, attached)
            plan = plans.local(text, attached, "auto", "mac")
        except plans.PlanError:
            return "needs_clarification"
        if plan:
            for i, step in enumerate(plan, 1):
                if step.tool == "publish" and step.depends != tuple(range(1, i)):
                    return "missing_evidence"
                if step.tool == "verify" and step.depends != (i - 1,):
                    return "missing_document"
            return " ".join(step.tool + ":" + step.target for step in plan)
    tool = routing.simple_action(text, attached)
    if not tool and getattr(routing, "direct_chat", lambda _: False)(text):
        tool = "chat"
    if not tool:
        return "needs_model_classifier"
    target = routing.scope(text, "auto", "mac")
    target = routing.refine_scope(text, "auto", target, tool)
    return tool + ":" + ("hub" if tool in ("remember", "recall") else target)


if __name__ == "__main__":
    cases = [
        json.loads(l)
        for l in (here / "cases.jsonl").read_text().splitlines()
        if l.strip()
    ]
    failures = []
    for case in cases:
        actual = observe(case)
        if actual != case["expect"]:
            failures.append(dict(**case, actual=actual))
    result = dict(
        cases=len(cases), passed=len(cases) - len(failures), failures=failures
    )
    if opts.json:
        print(json.dumps(result, ensure_ascii=False))
    else:
        print(
            f"Offline routing: {result['passed']}/{len(cases)} match the expected operations and targets"
        )
        for f in failures:
            print(
                f"  {f['id']:02d} {f['prompt']} -> {f['actual']} (wanted {f['expect']})"
            )
    raise SystemExit(int(bool(failures)))

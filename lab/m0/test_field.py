"""Local checks only. This module never starts a peer or an SSH connection."""

import copy
import ipaddress
import unittest
from pathlib import PureWindowsPath

from field_trial import validate
from verify_field import series, verify_group


def example():
    def row(i):
        a = 1 + 2 * i
        name = f"restart-{i + 1:02d}"
        history = []
        for n, op in enumerate(["open", "start", "checkpoint", "start", "cancel"]):
            history.append(
                {
                    "op": op,
                    "phase": ["planned", "working", "working", "working", "cancelled"][
                        n
                    ],
                    "actor": "aaabc"[n],
                    "epoch": a + (n >= 3),
                    "index": 1 + n + 8 * i,
                    "task": name,
                }
            )
        return {
            "task": name,
            "epochs": [a, a + 1, a + 2],
            "events": history,
            "checkpoint": "f" * 64,
            "resumed_checkpoint": "f" * 64,
            "before_kernel": "codex-simulated",
            "resumed_kernel": "phuket-simulated",
            "missing": "MISSING_INPUT",
            "stale": "STALE_EPOCH",
            "ms": 100 + i,
            "writes": 0,
        }

    return {
        "group": 2,
        "platforms": ["macOS", "Windows", "Linux"],
        "holder_order": ["a", "b"],
        "samples": [row(0), row(1)],
        "complete": True,
    }


class TestFieldEvidence(unittest.TestCase):
    def test_requires_unchanged_committed_history(self):
        proof = example()
        self.assertEqual(verify_group(proof), [100, 101])
        for mutate in [
            lambda row: row.update(writes=1),
            lambda row: row.update(stale="OK"),
            lambda row: row.update(resumed_checkpoint="c" * 64),
            lambda row: row["events"][0].update(index=2),
            lambda row: row["events"][1].update(phase="done"),
            lambda row: row["events"][3].update(actor="a"),
            lambda row: row["events"][3].update(epoch=1),
            lambda row: row.update(ms=-1),
            lambda row: row["events"].pop(),
        ]:
            wrong = copy.deepcopy(proof)
            mutate(wrong["samples"][1])
            with self.assertRaises(ValueError):
                verify_group(wrong)

    def test_no_double_count_or_silent_partial_run(self):
        proof = example()
        with self.assertRaises(ValueError):
            series([proof, proof])
        proof["complete"] = False
        summary = series([proof])
        self.assertEqual(summary["incomplete_groups"], [2])
        self.assertEqual(summary["median_ms"], 100.5)
        self.assertEqual(summary["p95_ms"], 101)

    def test_profile_rejects_foreign_endpoints_or_extra_commands(self):
        ips = [str(ipaddress.ip_address(0x64400001 + i)) for i in range(3)]
        root = "phuket-vote-" + "a" * 32
        other = (
            PureWindowsPath(r"C:\Users\Fixture\AppData\Local\Temp") / root
        ).as_posix()
        settings = {
            "a": {"ip": ips[0]},
            "b": {
                "ip": ips[1],
                "target": "Fixture@" + ips[1],
                "os": "win",
                "dir": other,
            },
            "c": {
                "ip": ips[2],
                "target": "fixture@" + ips[2],
                "os": "linux",
                "dir": "/tmp/" + root,
            },
        }
        self.assertEqual(list(validate(settings).values()), ips)
        for change in [
            lambda q: q["c"].update(ip=ips[0]),
            lambda q: q["a"].update(ip="127.0.0.1"),
            lambda q: q["c"].update(dir="/tmp/something-else"),
            lambda q: q["a"].update(command="extra"),
            lambda q: q["b"].update(target="user@" + ips[2]),
        ]:
            invalid = copy.deepcopy(settings)
            change(invalid)
            with self.assertRaises(RuntimeError):
                validate(invalid)


if __name__ == "__main__":
    unittest.main()

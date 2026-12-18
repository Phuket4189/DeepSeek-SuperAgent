"""Schema for a local cross-device inspection. Measurements never require an LLM."""

import json


def checked_sample(value):
    try:
        item = json.loads(value)
        if not isinstance(item, dict):
            return None
        # Keep report input small, free of control characters and Markdown separators.
        clean = {}
        for key in ("System", "GPU"):
            x = item.get(key)
            if (
                not isinstance(x, str)
                or len(x) > 240
                or any(ord(c) < 32 or c == "|" for c in x)
            ):
                return None
            clean[key] = x
        for key in ("Cores", "RamMB", "FreeGB", "Load", "Micros", "Primes"):
            n = item.get(key)
            if type(n) is not int or n < 0 or n > 10**10:
                return None
            clean[key] = n
        if (
            not clean["System"]
            or clean["Cores"] < 1
            or clean["Load"] > 100
            or clean["Micros"] <= 0
            or clean["Primes"] != 348513
        ):
            return None
        return clean
    except (TypeError, ValueError, RecursionError):
        return None


def destination(task):
    target = task["target"]
    return "auto" if target == "all" or "," in target else target

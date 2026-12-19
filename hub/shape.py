"""Conservative, value-free shape learning for a configured read-only JSON probe."""

import hashlib
import json

LEARN = 3
MAX_FIELDS = 128


def install(db):
    db.execute("""CREATE TABLE IF NOT EXISTS response_shapes(
       id TEXT PRIMARY KEY, scope TEXT NOT NULL, samples INTEGER NOT NULL, fields TEXT NOT NULL)""")


def scope(target):
    return hashlib.sha256(
        json.dumps(
            [target.port, target.path, target.field, target.shape_epoch]
        ).encode()
    ).hexdigest()


def fingerprint(doc):
    """Track only object paths, shallow types and array presence, never keys or values."""
    fields = {}

    def visit(mapping, path):
        if len(path) >= 4:
            return
        for key, val in mapping.items():
            if len(fields) >= MAX_FIELDS:
                raise OverflowError
            parts = path + [key]
            ident = hashlib.sha256(
                json.dumps(parts, ensure_ascii=True).encode()
            ).hexdigest()[:24]
            fields[ident] = (
                "boolean"
                if isinstance(val, bool)
                else "number"
                if type(val) in (int, float)
                else "object"
                if isinstance(val, dict)
                else "array"
                if isinstance(val, list)
                else "null"
                if val is None
                else "string"
            )
            if isinstance(val, dict):
                visit(val, parts)

    if not isinstance(doc, dict):
        return None
    try:
        visit(doc, [])
    except OverflowError:
        return None
    return fields


def compare(s, target, reading, learn=False):
    data = reading.copy()
    current = data.pop("_shape", None)
    if not target.track_shape or data.get("ok") is not True:
        return data
    if current is None:
        return dict(data, ok=None, code="shape_unavailable")
    signature = scope(target)
    row = s.one(
        "SELECT samples,fields FROM response_shapes WHERE id=? AND scope=?",
        target.id,
        signature,
    )
    n = row["samples"] if row else 0
    stable = json.loads(row["fields"]) if row else {}
    if n < LEARN and learn:
        if n:
            stable = {p: k for p, k in stable.items() if current.get(p) == k}
        else:
            stable = {p: k for p, k in current.items() if k != "null"}
        n = n + 1 if stable else 0
        s.db.execute(
            """INSERT INTO response_shapes VALUES(?,?,?,?)
           ON CONFLICT(id) DO UPDATE SET scope=excluded.scope,samples=excluded.samples,fields=excluded.fields""",
            (target.id, signature, n, json.dumps(stable, sort_keys=True)),
        )
    data.update(baseline_samples=n, stable_fields=len(stable))
    if n < LEARN:
        return data
    missing = [p for p in stable if p not in current]
    changed = [p for p, k in stable.items() if p in current and current[p] != k]
    if missing or changed:
        data.update(ok=False, code="schema", missing=len(missing), changed=len(changed))
    return data

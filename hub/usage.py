"""Account for model attempts on the event loop. Never store request bodies in the ledger."""

import asyncio
import time
from contextvars import ContextVar

_active = ContextVar("usage", default=None)


def install(db):
    db.executescript("""
        CREATE TABLE IF NOT EXISTS metered_tasks(
            task INTEGER PRIMARY KEY REFERENCES tasks(id));
        CREATE TABLE IF NOT EXISTS model_calls(
            id INTEGER PRIMARY KEY, task INTEGER NOT NULL REFERENCES tasks(id),
            phase TEXT NOT NULL, status TEXT NOT NULL, ms INTEGER, input INTEGER,
            output INTEGER, total INTEGER);
        CREATE INDEX IF NOT EXISTS model_calls_task ON model_calls(task,id);
        UPDATE model_calls SET status='interrupted' WHERE status='pending';
    """)


def tokens(raw):
    def field(key):
        n = raw.get(key) if isinstance(raw, dict) else None
        return n if type(n) is int and 0 <= n <= 10**10 else None

    i, o, t = field("prompt_tokens"), field("completion_tokens"), field("total_tokens")
    if t is None and i is not None and o is not None:
        t = i + o
    return i, o, t


async def attributed(db, task, phase, coro):
    marker = _active.set((db, task, phase))
    try:
        return await coro
    finally:
        _active.reset(marker)


async def request(fn, *args):
    context = _active.get()
    if context:
        db, task, phase = context
        with db:
            ident = db.execute(
                "INSERT INTO model_calls(task,phase,status) VALUES(?,?,'pending')",
                (task, phase),
            ).lastrowid
    start = time.monotonic()
    counters = (None, None, None)
    status = "interrupted"
    try:
        text, raw = await asyncio.to_thread(fn, *args)
        counters = tokens(raw)
        status = "returned"
        return text
    except Exception as exc:
        status = "error"
        counters = tokens(getattr(exc, "usage", None))
        raise
    finally:
        if context:
            with db:
                db.execute(
                    "UPDATE model_calls SET ms=?,status=?,input=?,output=?,total=? WHERE id=?",
                    (
                        round((time.monotonic() - start) * 1000),
                        status,
                        *counters,
                        ident,
                    ),
                )


def summary(store, tid):
    if not store.one("SELECT 1 FROM metered_tasks WHERE task=?", tid):
        return None
    items = store.rows(
        "SELECT phase,status,ms,input,output,total FROM model_calls WHERE task=? ORDER BY id",
        tid,
    )
    known = [x["total"] for x in items if x["total"] is not None]
    return {
        "requests": len(items),
        "tokens": sum(known) if len(known) == len(items) else None,
        "known_tokens": sum(known),
        "calls": items,
    }

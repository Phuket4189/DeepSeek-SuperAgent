"""Recent tool delivery evidence. No prompts or model output enter this store."""

import json

from routing import LABELS

WINDOW = 24
LIFETIME = 14 * 86400
HALF_LIFE = 3 * 86400


def install(db):
    db.executescript("""
        CREATE TABLE IF NOT EXISTS delivery_samples(
            id INTEGER PRIMARY KEY, job INTEGER NOT NULL REFERENCES jobs(id),
            worker TEXT NOT NULL, tool TEXT NOT NULL, expired INTEGER NOT NULL,
            observed INTEGER NOT NULL);
        CREATE INDEX IF NOT EXISTS latest_delivery ON delivery_samples(worker,tool,id DESC);
        CREATE TABLE IF NOT EXISTS last_decision(
            job INTEGER PRIMARY KEY REFERENCES jobs(id), options TEXT NOT NULL);
    """)


def record(store, job, now, expired):
    """Count accepted tool results and lease expiry, not user input or provider errors."""
    if job["worker"] not in LABELS:
        return
    row = store.one(
        """SELECT coalesce(w.tool,t.action) AS tool FROM jobs j
                  JOIN tasks t ON j.task=t.id LEFT JOIN workflow_steps w ON w.job=j.id
                  WHERE j.id=?""",
        job["id"],
    )
    tool = row["tool"]
    store.db.execute(
        "INSERT INTO delivery_samples(job,worker,tool,expired,observed) VALUES(?,?,?,?,?)",
        (job["id"], job["worker"], tool, int(expired), now),
    )
    store.db.execute(
        """DELETE FROM delivery_samples WHERE worker=? AND tool=? AND id NOT IN
               (SELECT id FROM delivery_samples WHERE worker=? AND tool=? ORDER BY id DESC LIMIT ?)""",
        (job["worker"], tool, job["worker"], tool, WINDOW),
    )


def adjustment(store, tool, now):
    by_worker = {}
    for r in store.rows(
        """SELECT observed,worker,expired FROM delivery_samples
               WHERE tool=? AND observed>=?""",
        tool,
        now - LIFETIME,
    ):
        by_worker.setdefault(r["worker"], []).append(r)
    data = {}
    for worker, rows in by_worker.items():
        weight = loss = 0
        for r in rows:
            w = 2 ** (-max(0, now - r["observed"]) / HALF_LIFE)
            weight += w
            loss += w * r["expired"]
        # Minimum sample count, a fixed prior and a cap guard against noisy early data.
        penalty = min(18, 36 * loss / (weight + 8)) if len(rows) >= 3 else 0
        data[worker] = dict(
            count=len(rows),
            expired=sum(r["expired"] for r in rows),
            penalty=round(penalty, 2),
        )
    return data


def remember(store, jid, choices, conditions):
    options = [
        dict(worker=name, score=score, reason=why, history=conditions.get(name))
        for score, name, why in choices
    ]
    store.db.execute(
        """INSERT INTO last_decision(job,options) VALUES(?,?)
           ON CONFLICT(job) DO UPDATE SET options=excluded.options""",
        (jid, json.dumps(options, ensure_ascii=False)),
    )


def attach(store, task):
    records = store.rows(
        """SELECT r.job,r.options FROM last_decision r JOIN jobs j ON j.id=r.job
                          WHERE j.task=? AND j.worker!=''""",
        task["id"],
    )
    by_id = {r["job"]: json.loads(r["options"]) for r in records}
    for job in task["jobs"]:
        if job["id"] in by_id:
            job["candidates"] = by_id[job["id"]]

"""Exercise a deterministic 2.1.0 fixture and inspect an offline backup, never a live hub."""

import hashlib
import json
import sqlite3
import sys
import tempfile
from contextlib import closing
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(ROOT / "hub"))
from db import VERSION, Store  # noqa: E402

MAPPING = json.loads((HERE / "legacy-map.json").read_text(encoding="utf-8"))


def require(ok, why):
    if not ok:
        raise ValueError(why)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def seed(path):
    require(not path.exists(), "fixtures require a new database")
    with closing(Store(str(path)).db) as db:
        with db:
            db.execute("UPDATE threads SET updated=1")
            require(
                db.execute("SELECT count(*) FROM tasks").fetchone()[0] == 0,
                "account must start empty",
            )
            db.executemany(
                """INSERT INTO tasks(id, nonce,thread,source,text,requested,action,status,created,updated)
                   VALUES(?,?,'main','mac','synthetic','auto',?,?,1,1)""",
                [
                    (1, "order-001", "workflow", "done"),
                    (2, "order-002", "watch", "attention"),
                    (3, "order-003", "workflow", "paused"),
                    (4, "order-004", "", "planning"),
                ],
            )
            db.execute("UPDATE tasks SET filename='input.csv',filetext='amount\n46\n' WHERE id=1")
            db.execute(
                """INSERT INTO jobs(id,task,required,worker,status,result,artifact,digest)
                          VALUES(1,1,'1','linux','done','46','output.md',?)""",
                (digest(b"46"),),
            )
            db.executescript("""
              INSERT INTO events VALUES(1,1,1,'done','linux','fixture');
              INSERT INTO thread_notes VALUES('main','one page',2,'mac',1);
              INSERT INTO memories VALUES(1,'synthetic only','mac',1);
              INSERT INTO workflow_steps VALUES(1,1,1,'publish','linux','[]',1,0,0);
              INSERT INTO recipes VALUES(1,'format',1,'[]',1,'mac',1,0);
              INSERT INTO task_inputs VALUES(3,'artifact',1,NULL,1,1);
              UPDATE task_inputs SET expected=(SELECT digest FROM jobs WHERE id=1);
              INSERT INTO feedback VALUES(1,'ok','','mac',1,2);
              INSERT INTO metered_tasks VALUES(4);
              INSERT INTO model_calls VALUES(1,4,'plan','pending',0,NULL,NULL,NULL);
              INSERT INTO delivery_samples VALUES(1,1,'linux','publish',0,1);
              INSERT INTO last_decision VALUES(1,'[]');
              INSERT INTO sensors(id,kind,label,policy,mode,exercise,current_task)
                VALUES('fixture','http','orders','{}','observe',1,2);
              INSERT INTO observations(task,sensor,unique_key,code,severity,exercise,observed,
                last_seen,initial,latest,state,revision)
                VALUES(2,'fixture','issue-001','wrong_value','warn',1,1,2,'{}','{}','attention',3);
              INSERT INTO observation_budget VALUES(2,1,'check');
              INSERT INTO service_cycles VALUES('fixture','fixture.service','boot-a',0,1);
              INSERT INTO release_checks VALUES(1,'fixture',1,'v1','v2','done',1);
              INSERT INTO response_shapes VALUES('fixture','only-here',3,'{}');
            """)


def inspect_backup(path):
    """Internal-only inspection of a *closed*, standalone SQLite backup."""
    for suffix in ("-wal", "-journal"):
        require(not Path(str(path) + suffix).exists(), "not a standalone snapshot")
    before = digest(path.read_bytes())
    with closing(sqlite3.connect(path.as_uri() + "?mode=ro&immutable=1", uri=True)) as db:
        db.execute("PRAGMA query_only = ON")
        require(db.execute("PRAGMA integrity_check").fetchall() == [("ok",)], "integrity")
        require(not db.execute("PRAGMA foreign_key_check").fetchall(), "foreign key")
        actual = {
            x[0]
            for x in db.execute(
                "SELECT name FROM sqlite_master WHERE type='table' AND name NOT LIKE 'sqlite_%'"
            )
        }
        require(actual == MAPPING["tables"].keys(), "table mapping drift")
        ledger = {}
        for table in sorted(actual):
            rows = db.execute(f'SELECT * FROM "{table}" ORDER BY rowid').fetchall()
            require(rows, "fixture lacks " + table)
            ledger[table] = {"rows": len(rows), "sha256": digest(json.dumps(rows).encode())}
        require(
            db.execute("SELECT status FROM tasks ORDER BY id").fetchall()
            == [("done",), ("attention",), ("paused",), ("planning",)],
            "task states",
        )
        require(
            db.execute("SELECT state,revision FROM observations").fetchone() == ("attention", 3),
            "review drift",
        )
        require(
            db.execute("SELECT status FROM model_calls").fetchone() == ("pending",), "usage drift"
        )
        require(
            db.execute("SELECT filetext FROM tasks WHERE id=1").fetchone() == ("amount\n46\n",),
            "lost attachment",
        )
        proof = db.execute("""SELECT j.result, j.digest, i.expected FROM jobs j JOIN task_inputs i
                              ON j.id=i.artifact WHERE i.task=3""").fetchone()
        require(proof and digest(proof[0].encode()) == proof[1] == proof[2], "artifact drift")
    require(digest(path.read_bytes()) == before, "inspection changed database")
    return ledger


def main():
    require(VERSION == MAPPING["version"], "legacy version drift")
    routes = (ROOT / "evals/cases.jsonl").read_text(encoding="utf-8").splitlines()
    require(len(routes) == MAPPING["routes"], "legacy route set changed")
    with tempfile.TemporaryDirectory(prefix="phuket-fixture-") as tmp:
        root = Path(tmp)
        ledgers = []
        for name in ("first", "second"):
            folder = root / name
            folder.mkdir()
            source, target = folder / "source.db", folder / "offline.db"
            seed(source)
            with closing(sqlite3.connect(source.as_uri() + "?mode=ro", uri=True)) as live:
                with closing(sqlite3.connect(target)) as dest:
                    live.backup(dest)
            ledgers.append(inspect_backup(target))
        require(ledgers[0] == ledgers[1], "inconsistent snapshots")
        # A structurally valid snapshot can still contain an invalid artifact.
        with closing(sqlite3.connect(target)) as db:
            with db:
                db.execute("UPDATE jobs SET result='changed' WHERE id=1")
        try:
            inspect_backup(target)
        except ValueError as exc:
            require(str(exc) == "artifact drift", f"unexpected failure: {exc}")
        else:
            raise ValueError("corrupt artifact accepted")
        print(
            json.dumps(
                {
                    "commit": MAPPING["baseline"],
                    "version": VERSION,
                    "synthetic": True,
                    "readonly": True,
                    "workspaces": 2,
                    "tables": ledgers[0],
                    "corrupt_artifact_rejected": True,
                },
                indent=2,
                sort_keys=True,
            )
        )


if __name__ == "__main__":
    main()

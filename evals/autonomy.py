"""Black-box local rehearsal of autonomous detection. No user task, credentials, or model."""

import asyncio
import json
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT / "hub"))

import attention
import probes
from db import Store
from observer import Observer
from server import Hub


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


async def until(predicate, timeout=18):
    async with asyncio.timeout(timeout):
        while not predicate():
            await asyncio.sleep(0.15)


async def rehearse(directory):
    marker = directory / "release"
    marker.write_text("normal")
    api = subprocess.Popen(
        [
            sys.executable,
            "-I",
            "-u",
            str(ROOT / "examples" / "receipt_service.py"),
            "--marker",
            str(marker),
            "--lifetime",
            "70",
        ],
        stdout=subprocess.PIPE,
        text=True,
    )
    store = Store(directory / "replay.sqlite3")
    controller = Hub(store, None)
    watcher = None
    try:
        endpoint = json.loads(
            await asyncio.wait_for(asyncio.to_thread(api.stdout.readline), 6)
        )
        t = probes.Target(
            "exercise",
            "合计演练",
            "http",
            exercise=True,
            fixture="receipt-v1",
            field="total",
            expected=46,
            failures=2,
            recoveries=2,
            interval=3,
            **endpoint,
        )
        owner = Observer(controller, [t], False, 0)
        watcher = asyncio.create_task(owner.run())
        current = lambda: store.one("SELECT * FROM sensors WHERE id='exercise'")
        await until(lambda: current()["state"] == "healthy")
        require(not store.rows("SELECT id FROM tasks"), "baseline created work")
        print("PASS: HTTP 200, healthy contract, no task", flush=True)
        marker.write_text("bad")
        await until(
            lambda: store.one("SELECT 1 FROM observations WHERE state='attention'")
        )
        row = store.one("SELECT * FROM observations")
        initial = json.loads(row["initial"])
        require(
            initial["status"] == 200 and initial["actual"] == 36,
            "did not catch silent error",
        )
        task = store.task(row["task"])
        require(
            task["status"] == "attention" and len(task["jobs"]) == 0,
            "premature delivery",
        )
        require(
            "5/5" in task["output"] and task["usage"]["requests"] == 0,
            "missing verification",
        )
        print(
            "PASS: no submit call; wrong result detected, independently replayed and held for review",
            flush=True,
        )
        await until(lambda: current()["bad"] >= 3)
        marker.write_text("normal")
        await until(lambda: current()["state"] == "healthy")
        notes = attention.inbox(store)["cases"]
        require(
            len(notes) == 1
            and notes[0]["resolved"]
            and notes[0]["state"] == "attention",
            "bad dedup/recovery",
        )
        print(
            "PASS: one incident, recovery recorded, user decision still pending",
            flush=True,
        )
    finally:
        jobs = list(controller.background)
        if watcher:
            jobs.append(watcher)
        for job in jobs:
            job.cancel()
        await asyncio.gather(*jobs, return_exceptions=True)
        marker.write_text("stop")
        try:
            api.wait(timeout=3)
        except subprocess.TimeoutExpired:
            api.terminate()
            api.wait(timeout=3)
        api.stdout.close()
        store.db.close()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="superagent-rehearsal-") as tmp:
        asyncio.run(rehearse(Path(tmp)))

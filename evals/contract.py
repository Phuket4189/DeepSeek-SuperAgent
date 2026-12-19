"""Run a real Python-to-Go workflow offline. Transport and machine identities are simulated."""

import asyncio
import hashlib
import json
import os
import subprocess
import sys
import tempfile
from pathlib import Path

root = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(root / "hub"))
import attention
from db import Store
from observer import Observer
from plans import TOOLS
from probes import Target
from routing import SYSTEMS
from server import Hub


def check(condition, detail):
    if not condition:
        raise RuntimeError(detail)


def agent(binary, node, job):
    cmd = [str(binary), "-test.run=^TestLocalContract$"]
    result = subprocess.run(
        cmd,
        env=dict(os.environ, SUPERAGENT_CONTRACT="1"),
        input=json.dumps({"node": node, "job": job}),
        encoding="utf-8",
        capture_output=True,
        timeout=12,
    )
    check(result.returncode == 0, "Go test adapter failed: " + result.stdout[-320:])
    raw = next(
        line for line in result.stdout.splitlines() if line.startswith("CONTRACT ")
    )
    return json.loads(raw[9:])


async def run(path, binary):
    class NoModel:
        name = "not-configured"

    def connect():
        s = Store(path)
        for name, osname in SYSTEMS.items():
            s.hello(
                name,
                dict(os=osname, workflow=1, protocol=1, tools=list(TOOLS), cores=8),
                name,
            )
        return Hub(s, NoModel())

    hub = connect()

    async def rpc(device, op, **data):
        return await hub.dispatch(device, device, op, data)

    async def take(node):
        with hub.store.db:
            hub.store.schedule()
        return (await rpc(node, "poll", cores=8)).get("job")

    async def start(text, key, file=None):
        t = await rpc("mac", "submit", nonce=key, text=text, file=file)
        task = next(x for x in hub.store.pending() if x["id"] == t["id"])
        with hub.store.db:
            hub.store.start_plan(task)
        await hub.plan(task)
        return t["id"]

    async def finish(node, job):
        data = await asyncio.to_thread(agent, binary, node, job)
        return await rpc(node, "finish", **data)

    body = "\ufeff名称,金额\r\n甲,2.25\r\n乙,7.75\r\n"
    tid = await start(
        "Linux 统计表格，Windows 计算哈希，Mac 保存报告，最后复核报告",
        "contract-001",
        dict(name="fixture.csv", text=body),
    )
    left, right = await take("linux"), await take("windows")
    check(left and right and await take("mac") is None, "premature publish")
    await finish("linux", left)
    bad = agent(binary, "windows", right)
    bad["input_digest"] = "0" * 64
    await rpc("windows", "finish", **bad)
    check(hub.store.task(tid)["status"] == "failed", "tampering accepted")
    hub.store.db.close()
    hub = connect()
    await rpc("linux", "retry", id=tid)
    check(await take("linux") is None, "unaffected branch reran")
    await finish("windows", await take("windows"))
    pub = await take("mac")
    check("甲,2.25" not in pub["filetext"], "raw CSV reached publisher")
    await finish("mac", pub)
    with hub.store.db:
        hub.store.schedule()
    target = hub.store.task(tid)["jobs"][-1]["worker"]
    check(target in ("linux", "windows"), "independent verification was skipped")
    await finish(target, await take(target))
    task = hub.store.task(tid)
    check(
        task["status"] == "done" and task["usage"]["requests"] == 0,
        "local workflow incomplete",
    )
    check([j["attempt"] for j in task["jobs"]] == [1, 2, 1, 1], "bad retry history")
    artifact = await rpc("linux", "artifact", id=pub["id"])
    content = artifact["text"]
    check(hashlib.sha256(body.encode()).hexdigest() in content, "input digest mismatch")
    check("| 金额 | 2 | 0 | 10 | 5 |" in content, "bad analysis")
    check(
        hashlib.sha256(content.encode()).hexdigest() == artifact["digest"],
        "output digest mismatch",
    )
    print(
        "PASS: CSV → independent statistics and hash → failed digest → restart → one retry → verified file"
    )
    tid = await start("/selftest", "contract-002")
    jobs = {n: await take(n) for n in SYSTEMS}
    await asyncio.gather(*(finish(n, j) for n, j in jobs.items()))
    with hub.store.db:
        hub.store.schedule()
    dest = hub.store.task(tid)["jobs"][-1]["worker"]
    await finish(dest, await take(dest))
    report = hub.store.task(tid)
    check(report["output"].count("4 项检查通过") == 3, "self-test proof missing")
    print(
        "PASS: three simulated device identities, twelve real Go checks and one combined report"
    )
    watch = Observer(hub, [Target("inbox-mac", "Mac 收件", "folder", node="mac")])
    incoming = await rpc(
        "mac",
        "file_observed",
        name="sample.task.txt",
        intent="selftest",
        sha256="1" * 64,
        size=8,
    )
    with hub.store.db:
        claimed = attention.claim(hub.store, 100)
    run_task = asyncio.create_task(watch.prepare(claimed))
    await asyncio.sleep(0)
    jobs = {n: await take(n) for n in SYSTEMS}
    check(
        all(
            j and j["action"] == "selftest" and "sample.task.txt" not in str(j)
            for j in jobs.values()
        ),
        "untrusted file was passed to a device",
    )
    await asyncio.gather(*(finish(n, j) for n, j in jobs.items()))
    await asyncio.wait_for(run_task, 5)
    report = hub.store.task(incoming["id"])
    check(
        report["status"] == "attention" and "3 / 3 台通过" in report["output"],
        "not held for review",
    )
    check(all(not j["artifact"] for j in report["jobs"]), "premature publication")
    await rpc(
        "windows",
        "decide",
        id=incoming["id"],
        revision=report["observation"]["revision"],
        decision="accept",
    )
    approved = hub.store.task(incoming["id"])
    check(
        approved["status"] == "done" and approved["jobs"][-1]["artifact"],
        "missing approved artifact",
    )
    print(
        "PASS: local request event → real worker tools on three identities → held draft → explicit internal approval"
    )
    hub.store.db.close()


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="superagent-contract-") as directory:
        temp = Path(directory)
        exe = temp / ("worker.test.exe" if os.name == "nt" else "worker.test")
        subprocess.run(
            [os.getenv("GO", "go"), "test", "-c", "-o", str(exe), "./node"],
            cwd=root,
            check=True,
        )
        asyncio.run(run(temp / "test.sqlite3", exe))

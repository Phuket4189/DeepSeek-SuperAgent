"""Convert a typed local request into bounded work. File and model text never select commands."""

import asyncio
import time

import attention
import diagnostics
import workflows
from routing import LABELS

INTENTS = {
    "selftest": "终端工具自测",
    "status": "服务器状态复查",
    "capacity": "终端资源对照",
    "unrecognized": "请求未匹配",
}


def start_checks(s, tid, now):
    # Reuse any in-flight jobs after a restart. No second assignment for a completed check.
    existing = workflows.rows(s, tid)
    if existing:
        return True
    last = s.one(
        """SELECT max(o.observed) AS ts FROM observations o JOIN workflow_steps j ON j.task=o.task
                WHERE o.task!=? AND j.tool='selftest' AND o.observed>?""",
        tid,
        now - 300,
    )
    if last["ts"] is not None:
        return False
    for pos, (name, info) in enumerate(s.devices().items(), 1):
        if not (
            info["online"] and info.get("workflow") and "selftest" in info["tools"]
        ):
            continue
        job = s.db.execute(
            "INSERT INTO jobs(task,required,status) VALUES(?,?,'waiting')",
            (tid, "flow:" + str(pos)),
        ).lastrowid
        s.db.execute(
            """INSERT INTO workflow_steps(job,task,pos,tool,target,depends)
                  VALUES(?,?,?,'selftest',?,'[]')""",
            (job, tid, pos, name),
        )
    s.event(
        tid, "plan", "hub", "只向在线终端派发固定自测，使用合成数据，等待上限 45 秒"
    )
    s.schedule()
    return True


async def collect_checks(observer, item, timeout=45):
    s = observer.store
    tid = item["task"]
    if not observer.permit(item):
        return ""
    with s.db:
        if not start_checks(s, tid, int(time.time())):
            return (
                "5 分钟内已执行过收件自测，未重复派工。可在需要时手动发起 /selftest。"
            )
    until = time.monotonic() + timeout
    while observer.permit(item):
        jobs = workflows.rows(s, tid)
        if all(j["status"] in ("done", "failed", "cancelled") for j in jobs):
            break
        if time.monotonic() >= until:
            with s.db:
                attention.withdraw(s, tid)
            break
        await asyncio.sleep(0.4)
    if not observer.permit(item):
        return ""
    jobs = workflows.rows(s, tid)
    lines = [
        f"**{sum(j['status'] == 'done' for j in jobs)} / {len(LABELS)} 台通过** · 原始文件未交给其他终端，所有检查只使用合成数据。"
    ]
    by_target = {j["target"]: j for j in jobs}
    for name, title in LABELS.items():
        j = by_target.get(name)
        if not j:
            content = "未采样，提交时设备未在线或不支持该工具。"
        elif j["status"] == "done":
            content = j["result"]
        elif j["status"] == "failed":
            content = "本次检查未通过，请查看执行记录。"
        else:
            content = "等待超时，未取得可验证结果。"
        lines.append(f"## {title}\n\n{content}")
    return "\n\n".join(lines)


async def run(observer, item, facts):
    f = facts["initial"]
    intent = f["intent"]
    title = INTENTS[intent]
    s = observer.store
    with s.db:
        s.event(
            item["task"], "intent", "hub", "终端识别 · " + title + " · 不接受额外参数"
        )
    text = [f"# {title} · 内部草稿", f"来源 · {LABELS[f['node']]} 的专用收件目录"]
    if intent == "selftest":
        text.append(await collect_checks(observer, item))
    elif intent == "capacity":
        lines = [
            "| 设备 | 逻辑核心 | CPU 负载 | 可用空间 |",
            "| --- | --- | --- | --- |",
        ]
        for name, d in s.devices().items():
            if not d["online"]:
                lines.append(f"| {LABELS[name]} | 离线 | — | — |")
                continue
            lines.append(
                f"| {LABELS[name]} | {d['cores']} | {d['load']:.1f}% | {d['free_gb']} GiB |"
            )
        text.append("\n".join(lines))
    elif intent == "status":
        targets = [
            x
            for x in observer.targets.values()
            if x.kind in ("http", "service", "disk", "journal", "python")
            and not x.exercise
            and observer.allowed(x)
        ][:12]
        readings = await asyncio.gather(*(observer.read(x) for x in targets))
        facts["results"] = [
            {"label": t.label, "reading": r} for t, r in zip(targets, readings)
        ]
        text.append(
            f"**{sum(r['ok'] is True for r in readings)} / {len(targets)} 项正常** · 仅核查已启用的服务器来源。"
        )
        text.extend(
            f"- {t.label} · {diagnostics.describe(r)}"
            for t, r in zip(targets, readings)
        )
        if not targets:
            text.append("尚未配置可用的服务器来源。")
    else:
        text.append(
            "未执行文件里的指令。仅支持终端工具自测、服务器状态复查和终端资源对照。请在原机核对需要处理的内容。"
        )
    text.append("**原件 SHA-256**\n\n~~~\n" + f["sha256"] + "\n~~~")
    text.append(
        "只同步了意图编号、文件元数据与检查结果。原件内容未上传，未调用外部模型。"
    )
    return "\n\n".join(text)

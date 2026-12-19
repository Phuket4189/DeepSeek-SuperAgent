"""Typed local-file observations. Receive numbers and digests, never file bodies."""

import hashlib
import json
import math
import re
import time

import attention
from requests_local import INTENTS
from routing import LABELS, SECRET
from validation import check, string

EXTENSIONS = ("csv", "tsv", "md", "txt", "log", "json")
ALLOWED_LABELS = {
    "数量",
    "金额",
    "销售额",
    "价格",
    "销售量",
    "单价",
    "合计",
    "时长",
    "收入",
    "支出",
    "成本",
    "分数",
    "订单数",
    "amount",
    "total",
    "price",
    "quantity",
    "count",
    "duration",
    "value",
    "qty",
    "score",
    "cost",
}


def source_for(store, node):
    return store.one(
        "SELECT * FROM sensors WHERE id=? AND kind='folder' AND enabled=1",
        "inbox-" + node,
    )


def status(store, node, data):
    src = source_for(store, node)
    if not src or src["mode"] == "off":
        return False
    now = int(time.time())
    if data.get("inbox_ready") is True or data.get("inbox_ready") is False:
        ready = bool(data["inbox_ready"])
        state = "healthy" if ready else "unknown"
        if now - src["checked"] >= 30 or state != src["state"]:
            facts = {
                "ok": ready or None,
                "code": "monitoring" if ready else "unavailable",
            }
            store.db.execute(
                "UPDATE sensors SET state=?,facts=?,checked=? WHERE id=?",
                (state, json.dumps(facts), now, src["id"]),
            )
    return True


def number(n):
    return type(n) in (int, float) and abs(n) < 1e100 and math.isfinite(n)


def payload(data):
    allowed = {"name", "size", "sha256", "error", "rows", "fields", "metrics", "intent"}
    check(not set(data).difference(allowed), "仅允许提交统计数据")
    name = string(data.get("name"), 120)
    check(
        re.fullmatch(r"[\w][\w .()（）-]*\.(?:csv|tsv|txt|md|json|log)", name, re.I)
        and not SECRET.search(name)
        and not re.search(r"password|secret|credentials?|密码|口令|密钥", name, re.I),
        "文件名不适合自动处理",
    )
    sha = string(data.get("sha256"), 64)
    check(re.fullmatch("[a-f0-9]{64}", sha), "摘要无效")
    check(type(data.get("size")) is int and 0 <= data["size"] <= 192 * 1024, "文件过大")
    err = data.get("error", "")
    check(err in ("", "invalid_text", "invalid_table", "sensitive"), "不支持的文件状态")
    output = {"name": name, "size": data["size"], "sha256": sha, "error": err}
    if err:
        return output
    if "intent" in data:
        check(
            name.lower().endswith(".task.txt")
            and isinstance(data["intent"], str)
            and data["intent"] in INTENTS,
            "无效收件类型",
        )
        check(
            not set(data).intersection(("metrics", "rows", "fields")),
            "请求中不允许夹带其他参数",
        )
        output["intent"] = data["intent"]
        return output
    for key in ("rows", "fields"):
        val = data.get(key)
        check(type(val) is int and 0 <= val <= 200000, "错误的文件统计")
        output[key] = val
    values = data.get("metrics", [])
    check(type(values) is list and len(values) <= 24, "字段统计过多")
    metrics = []
    for pos, item in enumerate(values, 1):
        check(
            type(item) is dict
            and set(item) == {"index", "label", "count", "sum", "min", "max"},
            "数据列不完整",
        )
        col = item["index"]
        check(
            type(col) is int
            and 1 <= col <= output["fields"]
            and type(item["count"]) is int
            and 0 < item["count"] <= output["rows"],
            "列号或数值行数无效",
        )
        check(
            all(number(item[k]) for k in ("min", "max", "sum"))
            and item["min"] <= item["max"],
            "数值统计无效",
        )
        label = item["label"]
        check(
            type(label) is str and (not label or label in ALLOWED_LABELS),
            "未知列不能发送原始标题",
        )
        metrics.append(item)
    output["metrics"] = metrics
    return output


def receive(store, node, raw):
    src = source_for(store, node)
    check(src and src["mode"] == "auto", "该终端收件目录未开启")
    info = payload(raw)
    key = (
        "file-"
        + hashlib.sha256(
            (node + "\n" + info["name"] + "\n" + info["sha256"]).encode()
        ).hexdigest()
    )
    old = store.one("SELECT task FROM observations WHERE unique_key=?", key)
    if old:
        return {"id": old["task"], "duplicate": True}
    now = int(time.time())
    recent = store.one(
        "SELECT count(*) AS n FROM observations WHERE sensor=? AND observed>=?",
        src["id"],
        now - 60,
    )
    check(recent["n"] < 10, "收件队列繁忙，稍后再试")
    category = "invalid_file" if info["error"] else "new_file"
    if info.get("intent"):
        category = "local_request"
    info.update(code=category, node=node)
    reason = INTENTS.get(
        info.get("intent"), "文件需检查" if info["error"] else "已处理新文件"
    )
    tid = attention.open_case(
        store,
        src,
        category,
        info,
        now,
        unique=key,
        title=f"{LABELS[node]} · {reason} · {info['name']}",
        severity="warning" if info["error"] else "info",
    )
    store.event(tid, "edge", node, "本地读取并计算 SHA-256 · 文件原文未上传")
    return {"id": tid, "duplicate": False}


def render(facts):
    f = facts["initial"]
    title = "收件文件 · " + f["name"]
    b = ["# " + title, f"来源设备 · {LABELS[f['node']]}，共 {f['size']} 字节"]
    if f["error"]:
        reason = {
            "invalid_text": "编码不是可用的 UTF-8 文本。",
            "invalid_table": "表格为空、格式有误或列数过多。",
            "sensitive": "本地发现疑似敏感信息，已停止统计。",
        }
        b.append("**需要检查** · " + reason[f["error"]])
    else:
        if f["name"].lower().endswith((".csv", ".tsv")):
            b.append(
                f"已在原机统计 {f['rows']} 行数据、{f['fields']} 列。表头不计入行数。"
            )
            if f["metrics"]:
                table = [
                    "| 数值列 | 有效行 | 合计 | 均值 | 最小值 | 最大值 |",
                    "| --- | --- | --- | --- | --- | --- |",
                ]
                for m in f["metrics"]:
                    label = m["label"] or f"第 {m['index']} 列"
                    table.append(
                        f"| {label} | {m['count']} | {m['sum']:.10g} | {m['sum'] / m['count']:.10g} | {m['min']:.10g} | {m['max']:.10g} |"
                    )
                b.extend(["\n".join(table), "仅展示前 24 个匹配通用字段名的纯数值列。"])
            else:
                b.append("未发现可自动求和的纯数值列。")
        else:
            b.append(f"已在原机统计 {f['rows']} 行、{f['fields']} 个字符。")
    b.extend(
        [
            "## 原件摘要",
            "~~~\n" + f["sha256"] + "\n~~~",
            "未改动原件。仅同步文件名、摘要与统计信息，原始内容没有上传或发给模型。",
        ]
    )
    return "\n\n".join(b)

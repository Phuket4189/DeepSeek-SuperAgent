"""Create a private investigation from bounded facts. Model text is never executable."""

import json
import re
import time

import attention
from routing import SECRET

RECOMMENDATIONS = {
    "restart_loop": (
        "进程当前可能在运行，但最近出现密集的重启。",
        "对照计划发布、退出码和日志时间线，先确认是主动发布还是反复崩溃。",
    ),
    "schema": (
        "响应相对最近学习的稳定字段结构发生变化，即使 HTTP 仍然正常也可能影响调用方。",
        "对照发布前后的返回结构和调用方使用的字段。如是预期变更，人工确认后再更新基线。",
    ),
    "wrong_value": (
        "接口可达但返回值违反业务约定。可能涉及版本、过滤条件或计算逻辑。",
        "用固定样例重算预期值，比较最近发布前后的结果。",
    ),
    "missing_field": (
        "接口丢失约定字段。",
        "核对部署版本与响应结构，再重放同一只读请求。",
    ),
    "invalid_json": ("响应未能按 JSON 解析。", "核对服务版本、反向代理与内容类型。"),
    "http_status": (
        "服务未返回预期的 2xx。",
        "对照上游状态和应用错误计数，复现同一只读请求。",
    ),
    "service_down": (
        "服务进程已不在运行状态。",
        "先核对最近发布、依赖和错误日志，再决定是否回滚。",
    ),
    "disk_low": (
        "工作盘余量低于策略阈值，可能影响写入。",
        "由管理员核对空间占用，清理动作需另行确认。",
    ),
    "cpu_high": (
        "持续高负载可能影响服务响应。",
        "对照部署、作业时间和响应延迟，避免误判短时峰值。",
    ),
    "errors": (
        "业务日志出现异常信号，健康页正常也可能存在局部问题。",
        "按首次出现时间在原机查看异常详情，使用最小业务输入复现。",
    ),
    "syntax": (
        "登记的 Python 入口未通过语法解析。",
        "在开发副本修正报告行附近的语法，测试通过后再安排部署。",
    ),
    "slow": ("响应延迟持续超过阈值。", "结合负载和错误数量复查是否退化。"),
    "connection_error": (
        "本机健康接口连接失败。",
        "先核对服务状态，再核对监听地址与依赖。",
    ),
    "timeout": ("读取接口超时。", "核对服务负载、依赖响应和部署变更。"),
}
LABEL = {
    "missing": "稳定字段缺失数",
    "changed": "类型变化数",
    "stable_fields": "稳定字段数",
    "baseline_samples": "学习样本数",
    "load_1m": "1 分钟负载",
    "status": "HTTP 状态",
    "ms": "延迟（ms）",
    "field": "字段",
    "expected": "预期",
    "actual": "实际",
    "state": "服务状态",
    "recent_restarts": "近 5 分钟重启数",
    "restarts": "重启计数",
    "line": "行号",
    "release": "文件指纹",
    "total": "两分钟错误总数",
    "http5xx": "5xx",
    "traceback": "异常栈",
    "oom": "内存错误",
    "exception": "未处理异常",
    "timeout": "超时",
    "free_gb": "可用空间（GiB）",
    "load": "CPU 负载（%）",
    "limit": "阈值",
    "limit_ms": "延迟阈值（ms）",
}
PUBLIC_CODES = set(attention.CODES)
FIXES = {
    "sum_all": lambda rows: sum(rows),
    "same": lambda rows: sum(rows[:-1]),
    "first": lambda rows: rows[0] if rows else 0,
}
EXAMPLES = [([22, 14, 10], 46), ([7], 7), ([], 0), ([9, 0, 4], 13), ([1, 1, 1, 1], 4)]


def describe(data):
    parts = [attention.CODES.get(data.get("code"), "暂无结论")]
    for k, title in LABEL.items():
        if k in data and data[k] is not None:
            parts.append(f"{title} {data[k]}")
    return " · ".join(parts)


def packet(facts):
    """No source labels, hostnames, paths, release hashes, user messages or raw logs."""

    def reduce(item):
        result = {
            "code": item.get("code") if item.get("code") in PUBLIC_CODES else "unknown"
        }
        for k in LABEL:
            if k in ("field", "release", "server_free_gb"):
                continue
            if k in item and (
                type(item[k]) in (int, float, bool)
                or item[k] in ("ok", "active", "failed", "inactive", "running", "error")
            ):
                result[k] = item[k]
        return result

    return {
        "type": facts["kind"],
        "initial": reduce(facts["initial"]),
        "repeat": reduce(facts["repeat"]),
        "related": [reduce(x["reading"]) for x in facts["related"]],
        "follow": [reduce(x) for x in facts.get("follow", [])],
    }


def prompt(facts, exercise):
    spec = (
        "你是一名中文可靠性工程师。根据下列非敏感、结构化的观测，给用户准备内部诊断。"
        "只返回 JSON，不发指令、不提供 shell 命令，不宣称已修复或已发布。"
        '输出 {"hypothesis":"有证据支持的可能原因","check":"下一项核查","test":"回归通过条件","candidate":"none"}。'
        "每个说明不超过 42 个汉字。区分观察和猜测。"
    )
    if exercise:
        spec += (
            "演练项目的固定业务规则是合计所有行。隔离样例的实现为 return sum(rows[:-1])。"
            "输入 [22,14,10]，期望 46，实际 36。请从 sum_all（合计全部）、same（保留原实现）、"
            "first（只取首行）中选一个候选填入 candidate。程序将独立测试它。"
        )
    return [
        {"role": "system", "content": spec},
        {"role": "user", "content": json.dumps(packet(facts), separators=(",", ":"))},
    ]


def parse_reply(raw):
    answer = json.loads(raw)
    if type(answer) is not dict:
        raise ValueError("invalid model response")
    safe = {}
    for key in ("hypothesis", "check", "test"):
        value = answer.get(key)
        if (
            not isinstance(value, str)
            or not value.strip()
            or len(value) > 220
            or SECRET.search(value)
            or re.search(r"https?://|\x00|[\ud800-\udfff]", value)
        ):
            raise ValueError("unsafe or incomplete reply")
        safe[key] = " ".join(value.split()).strip()
    name = answer.get("candidate", "none")
    safe["candidate"] = name if type(name) is str and name in FIXES else "none"
    return safe


def experiment(choice):
    # Never eval/exec model output. Compare fixed functions only on synthetic inputs.
    candidate = choice if choice in FIXES else "sum_all"

    def grade(name):
        return sum(1 for rows, wanted in EXAMPLES if FIXES[name](rows) == wanted)

    before = grade("same")
    proposed = grade(candidate)
    fallback = proposed != len(EXAMPLES)
    if fallback:
        candidate = "sum_all"
    return dict(
        selected=candidate,
        before=before,
        proposed=proposed,
        after=grade(candidate),
        cases=len(EXAMPLES),
        fallback=fallback,
    )


def render(label, facts, reply, exercise=False):
    initial = facts["initial"]
    code = initial.get("code")
    why, next_step = RECOMMENDATIONS.get(
        code, ("观察到状态偏离目标。", "核对服务状态、依赖与最近发布。")
    )
    when = time.strftime(
        "%Y-%m-%d %H:%M:%S UTC", time.gmtime(initial.get("since", facts["at"]))
    )
    result = [
        f"# {label} · 诊断草稿",
        f"**首次异常** · {when} · 连续 {initial.get('consecutive', 1)} 次",
        "## 已完成的核查",
        "- 初次采样 · "
        + describe(initial)
        + "\n- 独立复查 · "
        + describe(facts["repeat"]),
    ]
    for row in facts["related"]:
        result.append(f"- {row['label']} · {describe(row['reading'])}")
    if facts.get("follow"):
        result.append(
            "- 追加核查 · " + " / ".join(describe(r) for r in facts["follow"])
        )
    system = facts.get("system", {})
    if system:
        result.append(
            f"- 服务器资源 · 可用 {system.get('server_free_gb', '—')} GiB，1 分钟负载 {system.get('load_1m', '—')}，逻辑核心 {system.get('server_cores', '—')}"
        )
    result.append("## 初步判断（待核实）")
    if reply:
        result.extend(
            [
                reply["hypothesis"],
                "## 建议核查",
                reply["check"],
                "## 验收条件",
                reply["test"],
            ]
        )
    else:
        result.extend(
            [
                why,
                "## 建议核查",
                next_step,
                "## 验收条件",
                "用相同条件连续复测，确认恢复且相关错误不再增加。",
            ]
        )
    if exercise:
        proof = experiment(reply and reply["candidate"])
        facts["exercise_tests"] = proof
        origin = (
            "DeepSeek 选定"
            if reply and reply["candidate"] in FIXES and not proof["fallback"]
            else "本地备选"
        )
        result.extend(
            [
                "## 隔离演练 · 候选修复",
                "输入 22、14、10，正确总额为 46。切片丢掉了最后一行。",
                "~~~diff\n-    return sum(rows[:-1])\n+    return sum(rows)\n~~~",
                f"{origin}，固定算例验证通过数从 {proof['before']}/{proof['cases']} 变为 {proof['after']}/{proof['cases']}。仅对隔离样例成立。",
            ]
        )
    result.append("**等待审查** · 尚未更改代码、重启业务服务或发送任何消息。")
    return "\n\n".join(result)

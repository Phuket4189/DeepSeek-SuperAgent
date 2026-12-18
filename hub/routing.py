"""Hard constraints are resolved locally. Model output is only a preference."""

import os
import re

LABELS = {
    name: os.getenv("SA_LABEL_" + name.upper(), label)
    for name, label in (("mac", "Mac"), ("windows", "Windows"), ("linux", "Linux"))
}
SYSTEMS = {"mac": "darwin", "windows": "windows", "linux": "linux"}
ACTIONS = {
    "chat": "对话",
    "system": "设备检查",
    "benchmark": "CPU 基准测试",
    "document": "生成文档",
    "report": "协作巡检报告",
    "workflow": "多步协作",
    "selftest": "终端自测",
    "publish": "保存报告",
    "verify": "复核报告",
    "hash": "文件校验",
    "analyze": "文件分析",
    "remember": "写入记忆",
    "recall": "读取记忆",
}
ALIAS = {
    "windows": r"(?<![a-z0-9])(?:windows(?:\s*11)?|win(?:10|11)?)(?![a-z0-9])|英伟达|微软电脑",
    "mac": r"(?<![a-z0-9])(?:macbook(?:[- ]?air)?|mac(?:os)?|osx)(?![a-z0-9])|苹果电脑|苹果本",
    "linux": r"(?<![a-z0-9])(?:linux|ubuntu|debian)(?![a-z0-9])",
}
ALL_SCOPE = re.compile(
    r"三台|各台|每一?台|所有(?:的)?(?:终端|设备|节点|电脑|机器|主机)|全部(?:终端|设备|电脑|节点|机器)|全网设备|哪台|哪一台|哪些电脑|(?:all|each) (?:nodes|devices|machines|computers)",
    re.IGNORECASE,
)
SECRET = re.compile(
    r"(?<![a-zA-Z0-9])sk-[a-zA-Z0-9_-]{16,}|(?:gh[pours]_|github_pat_)[a-z0-9_]{18,}|Bearer\s+[a-z0-9._-]{16,}|-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----|(?:密码|口令|password|api[_ -]?key|密钥)\s*(?:[=：:]|是|为|\n)\s*\S{4,}",
    re.IGNORECASE,
)
MEM = re.compile(
    r"^(?:请|麻烦)?(?:帮我)?(?:记住|记下|记一下|添加记忆|/remember\b|/记住)\s*[：:，,]?\s*(.+)$",
    re.DOTALL | re.IGNORECASE,
)
RECALL = re.compile(
    r"^(?:/memory|/memories|记忆列表|(?:请)?(?:列出|查看|显示|说说|告诉我)(?:我的|所有|全部|一下|你的|的|当前|共享|长期)*记忆|你(?:都)?记住了什么)[?？。!！ ]*$",
    re.IGNORECASE,
)
INFO = re.compile(
    r"硬件|系统(?:信息|版本|情况|配置|资源|概况)|设备(?:信息|概况|状态|配置|体检)|各自的?配置|电脑的?配置|机器的?配置|剩余空间|可用空间|磁盘|硬盘|显存|显卡|核数|处理器|内存|主机名|cpu|gpu|ram\b|disk\b|system info|操作系统|配置对比|设备巡检|资源占用|负载",
    re.IGNORECASE,
)
CHECK = re.compile(
    r"查|看|获取|列出|检测|汇报|对比|报告|给我|比较|显示|告诉我|多少|哪些|什么配置|还有|是否有|有没有|剩|概况|巡检|检查|show|check|list|report|inspect",
    re.IGNORECASE,
)
QUESTION = re.compile(
    r"原理|怎么(?:看|查|做|设置)|为什么|如何|教程|介绍|科普|解释|是什么|区别|写(?:一段)?代码|脚本|what is|how (?:can|do)",
    re.IGNORECASE,
)
DOC = re.compile(
    r"(?:保存|写入|存为|导出|创建|新建|生成|写一份|做一份|撰写|制作|整理成|给我一份).{0,32}?(?:文件|文档|报告|清单|计划|方案|周报|纪要|指南|总结|备忘录|markdown|\.md\b|手册|提纲)|(?:存为|保存为|导出为|写入)(?:一份|一个)?(?:文本|md\b)|\b(?:write|save|create).{0,30}(?:document|file|markdown|\.md\b)",
    re.IGNORECASE | re.DOTALL,
)


def scope(text, requested, source):
    if requested != "auto":
        return requested
    found = [
        n
        for n, pat in ALIAS.items()
        if re.search(pat, text, re.IGNORECASE)
        or (len(LABELS[n]) > 3 and LABELS[n].casefold() in text.casefold())
    ]
    if ALL_SCOPE.search(text):
        return "all"
    if len(found) > 1:
        if re.search(
            r"分别|各自|对比|比较|同时|一起|都|和|与|、|\band\b", text, re.IGNORECASE
        ):
            return ",".join(sorted(found))
        return "auto"
    if found:
        return found[0]
    if re.search(
        r"本机|这台(?:电脑|机器|主机|设备)|当前(?:终端|设备|电脑|机器)|\blocal(?:ly)?\b",
        text,
        re.IGNORECASE,
    ):
        return source
    if re.search(
        r"另一台|别的电脑|别的机器|其他(?:的)?(?:设备|电脑|终端|机器)|\bremote(ly)?\b",
        text,
        re.IGNORECASE,
    ):
        return "remote"
    if re.search(
        r"(?:有|带)\s*(?:独显|显卡|GPU)|NVIDIA|CUDA|英伟达|显存|独立显卡",
        text,
        re.IGNORECASE,
    ):
        return "gpu"
    return "auto"


def simple_action(text, has_file):
    if has_file:
        if re.search(
            r"\bsha[- ]?256\b|哈希|摘要值|校验(?:码|值)?", text, re.IGNORECASE
        ):
            return "hash"
        return "analyze"
    if MEM.match(text):
        return "remember"
    if RECALL.match(text):
        return "recall"
    if re.search(r"^/report\b", text, re.I) or (
        re.search(
            r"巡检|体检|硬件|设备配置|主机配置|电脑配置|设备性能|CPU 基准", text, re.I
        )
        and re.search(r"生成|汇总|整理|写|导出|输出|给我|形成|保存|出一份", text)
        and re.search(r"报告|文档|简报|结果表|对比表|\.md\b|markdown", text, re.I)
        and not QUESTION.search(text)
    ):
        return "report"
    if re.search(r"^(?:/system|/info|/status)\b", text, re.IGNORECASE):
        return "system"
    if re.search(
        r"^(?:/bench)\b|素数(?:筛|测试|基准)|跑分|CPU\s*(?:性能)?(?:基准|测速|测试)|(?:跑|运行|做|执行).{0,8}基准测试",
        text,
        re.IGNORECASE,
    ) and not QUESTION.search(text):
        return "benchmark"
    if DOC.search(text) and (
        not QUESTION.search(text)
        or re.search(r"保存为|存为|生成.{0,18}(文件|文档)|导出为", text)
    ):
        return "document"
    if (
        (
            INFO.search(text)
            or ("配置" in text and (ALL_SCOPE.search(text) or CHECK.search(text)))
        )
        and not QUESTION.search(text)
        and (CHECK.search(text) or len(text) < 28)
    ):
        return "system"
    return None


def target_list(target):
    if target == "all":
        return list(LABELS)
    if "," in target:
        return target.split(",")
    return [target]


def rank(task, required, nodes, busy, previous, attempted, now, reliability=None):
    """Order online, compatible, available devices. No soft score can bypass a constraint."""
    candidates = []
    for name, info in nodes.items():
        if not info.get("online") or name in busy:
            continue
        if required in LABELS and name != required:
            continue
        if required == "remote" and name == task["source"]:
            continue
        if required == "gpu" and not info.get("gpu"):
            continue
        if task["action"] not in info.get("tools", []):
            continue
        score = 0
        why = []
        if required in LABELS:
            score += 100
            why.append("符合指定设备")
        if name != task["source"]:
            score += 38
            why.append("跨端执行")
        if task["prefer"] == name:
            score += 32
            why.append("模型推荐")
        if required == "gpu":
            why.append("检测到独立显卡")
        if task["action"] in ("benchmark", "hash", "analyze"):
            score += min(info["cores"], 32) * 2.8
            why.append(str(info["cores"]) + " 个逻辑核心")
        if previous == name and task["action"] in ("chat", "document"):
            score += 10
            why.append("延续上次会话")
        load = info.get("load", 0)
        score -= load * 0.46
        if name in attempted:
            score -= 120
            why.append("此前尝试过此设备")
        idle = min(12, max(0, now - info.get("last_job", 0)) / 10)
        score += idle
        observed = (reliability or {}).get(name)
        if observed and observed["penalty"]:
            score -= observed["penalty"]
            why.append(
                f"同类任务近 {observed['count']} 次有 {observed['expired']} 次超时，扣 {observed['penalty']:g} 分"
            )
        why.append("CPU 负载 " + str(round(load)) + "%")
        candidates.append((round(score, 2), name, " · ".join(why)))
    return sorted(candidates, reverse=True)


def refine_scope(text, requested, dest, action):
    """Mentioning multiple platforms in a question should not multiply model charges."""
    if requested != "auto":
        return requested
    if (
        action == "report"
        and dest == "auto"
        and re.search(r"^/report\b|联合|协作|全网|跨端|跨设备", text, re.I)
    ):
        return "all"
    if action in ("chat", "document") and (dest == "all" or "," in dest):
        if not re.search(
            r"分别(?:在|让)|各自(?:运行|执行|写|生成|回答)|每台.{0,8}各.{0,4}(?:执行|生成|保存)|每台(?:电脑|设备|机器|终端)?(?:都|各)(?:回答|生成|写|保存)",
            text,
        ):
            return "auto"
    if (
        action in ("chat", "document")
        and dest == "gpu"
        and not re.search(r"在|使用|用有|交给|分配", text)
    ):
        return "auto"
    return dest


def direct_chat(text):
    """An explicit text-only request needs no separate classifier call."""
    return bool(
        re.search(
            r"^(?:请|麻烦)?(?:你)?(?:帮我)?(?:你好[！!。]?$|翻译|润色|解释|改写|用一句话|把.{0,50}翻译|刚才|上轮|上一条|上条消息|继续上|hello\b|translate\b|explain\b)",
            text,
            re.I,
        )
    ) and not re.search(r"导出|保存|写入|发到|执行|生成.{0,8}(?:文件|文档|报告)", text)

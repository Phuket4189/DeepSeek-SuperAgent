"""Bounded plans: the only things a planner may choose are tools, targets and edges."""

import re
from dataclasses import asdict, dataclass

from routing import ALIAS, ALL_SCOPE, INFO, LABELS, MEM, QUESTION, scope, target_list

MAX_STEPS = 10
TOOLS = {
    "system": "设备检查",
    "benchmark": "CPU 基准",
    "analyze": "附件统计",
    "hash": "附件校验",
    "selftest": "终端自测",
    "publish": "保存报告",
    "verify": "复核报告",
}
INPUT_TOOLS = {"analyze", "hash"}
OUTPUT_TOOLS = {"publish", "verify"}
TARGETS = {*LABELS, "all", "auto", "gpu", "remote"}
PREVIEW = re.compile(r"^/plan(?:\s+|$)", re.I)
DIAGNOSTIC = re.compile(
    r"^/selftest\b|(?:运行|执行|做|跑|启动|进行).{0,16}(?:端侧自测|终端自测|三端自测|跨端自测|工具自测|回归自测)",
    re.I,
)
BENCH = re.compile(r"基准(?:测试)?|跑分|素数筛|测速|benchmark", re.I)
DIGEST = re.compile(r"摘要值|散列|哈希|校验|SHA[- ]?256|\bhash\b|checksum", re.I)
STATS = re.compile(
    r"分析|统计|求和|汇总数据|行数|合计|均值|平均|analy[zs]e|stats|count|total", re.I
)
SAVE = re.compile(
    r"保存|存到|落盘|另存|写成|生成|汇总|合并|导出|出一份|整理成|写一份|写简报|出报告|写报告|制作|save|export|publish|combine|write.{0,16}report",
    re.I,
)
REVIEW = re.compile(r"复核|二次校验|验证(?:最终|生成|交付|报告|产物)|verify", re.I)
FILE = re.compile(r"附件|表格|文件|csv|tsv|file", re.I)
SPLIT = re.compile(
    r"、(?=(?:在|由|让)?\s*(?:mac|linux|windows|win|ubuntu|苹果))|[，。；;,\n]|(?:然后|最后|接着|再由|再让|再交给|后交给|同时让|并由|随后|并在|再在|再将|并将|并把|同时在|之后由|后由|->|→)|\b(?:then|and then)\b",
    re.I,
)
NO_ACTION = re.compile(
    r"不要|禁止|别再|不需要|无需|不用|暂不|不必|别写|不允许|别保存|do not|don't", re.I
)


class PlanError(ValueError):
    pass


@dataclass(frozen=True)
class Step:
    tool: str
    target: str
    depends: tuple[int, ...] = ()

    def public(self):
        return dict(asdict(self), label=TOOLS[self.tool])


def checked(raw, has_file, requested="auto"):
    """Normalize a topological list, expand all, reject hidden fields and privilege changes."""
    if (
        type(raw) is not list
        or not 1 <= len(raw) <= MAX_STEPS
        or requested not in TARGETS
    ):
        raise PlanError("计划必须包含 1 至 10 个有序步骤")
    steps = []
    expanded = {}
    seen = set()
    published = 0
    for idx, item in enumerate(raw, 1):
        if type(item) is not dict or set(item) - {"tool", "target", "depends"}:
            raise PlanError("步骤只接受工具、设备和依赖编号")
        tool = item.get("tool")
        target = item.get("target", "auto")
        deps = item.get("depends", [])
        if type(tool) is not str or tool not in TOOLS:
            raise PlanError("计划包含未开放的工具")
        if type(target) is not str or target not in TARGETS:
            raise PlanError("计划包含未登记的设备")
        if (
            type(deps) is not list
            or len(deps) > MAX_STEPS
            or any(type(i) is not int or i < 1 or i >= idx for i in deps)
        ):
            raise PlanError("步骤只能依赖先前的步骤")
        if tool in INPUT_TOOLS and not has_file:
            raise PlanError("该步骤需要先添加附件")
        if requested not in ("auto", "all"):
            if target not in ("auto", requested):
                raise PlanError("计划和手动选择的设备有冲突，请改用自动分配或调整任务")
            target = requested
        if requested == "all" and target == "auto" and tool not in OUTPUT_TOOLS:
            target = "all"
        links = tuple(sorted({pos for i in deps for pos in expanded[i]}))
        if tool == "publish":
            if published or not steps or target == "all":
                raise PlanError("一个计划最多保存一份报告，且必须有上游结果")
            # No planner may omit required evidence when producing a deliverable.
            links = tuple(range(1, len(steps) + 1))
            published = len(steps) + 1
        elif tool == "verify":
            if not published or target == "all" or idx != len(raw):
                raise PlanError("复核必须是保存报告后的最后一步")
            links = (published,)
        elif published:
            raise PlanError("请先采集数据，再汇总报告")
        expanded[idx] = []
        for dest in target_list(target):
            if (tool, dest) in seen or len(steps) >= MAX_STEPS:
                raise PlanError("步骤重复或超过十步上限")
            seen.add((tool, dest))
            steps.append(Step(tool, dest, links))
            expanded[idx].append(len(steps))
    return steps


NEGATIVE_CLAUSE = re.compile(
    r"^(?:请|也|但|并|且|还|同时|还是|然后|另外|注意|切记|务必|再|更|千万|\s)*(?:不要|禁止|别再|不需要|无需|不用|暂不|不必|别|不允许|do not|don't)\s*(.*)$",
    re.I,
)
OPERATIONS = {
    "analyze": STATS,
    "hash": DIGEST,
    "publish": re.compile(SAVE.pattern + "|写报告|写文件", re.I),
    "benchmark": BENCH,
    "verify": REVIEW,
    "system": INFO,
    "selftest": re.compile("自测|selftest", re.I),
}


def positive_request(text, has_file):
    """Strip only separate, unambiguous prohibitions. Never guess a conflicting action."""
    if not NO_ACTION.search(text) or MEM.match(text):
        return text
    prefix = "/plan " if PREVIEW.match(text) else ""
    body = PREVIEW.sub("", text)
    kept = []
    forbidden = set()
    for part in re.split(r"[，。；;,\n]", body):
        segment = part.strip()
        if not segment:
            continue
        m = NEGATIVE_CLAUSE.match(segment)
        if not m:
            if NO_ACTION.search(segment) and (
                has_file or any(rx.search(segment) for rx in OPERATIONS.values())
            ):
                raise PlanError("操作和限制混在同一句中，请分开说明需要执行的步骤")
            kept.append(segment)
            continue
        negative = m.group(1)
        kinds = {k for k, rx in OPERATIONS.items() if rx.search(negative)}
        if re.search(r"提及|谈|赘述|长篇|废话|寒暄|解释原因", negative):
            # A writing preference still belongs in the model prompt.
            continue
        if not kinds or any(re.search(p, negative, re.I) for p in ALIAS.values()):
            raise PlanError("排除的操作或设备不明确，请只列出要执行的目标")
        forbidden.update(kinds)
    positive = "，".join(kept)
    if not positive or any(OPERATIONS[k].search(positive) for k in forbidden):
        raise PlanError("没有明确的可执行步骤，或要求相互冲突")
    if (
        forbidden
        and has_file
        and not (STATS.search(positive) or DIGEST.search(positive))
    ):
        raise PlanError("请明确指定附件需要的统计或校验操作")
    if forbidden and not has_file:
        if (
            prefix
            or not any(rx.search(positive) for rx in OPERATIONS.values())
            or ("benchmark" in forbidden and re.search(r"巡检|/report", positive))
        ):
            raise PlanError("无法确认排除条件，请列出需要执行的步骤")
    return prefix + positive


def clauses(text):
    """Keep ordering words. A comma alone permits concurrency."""
    start = 0
    sequential = False
    for match in SPLIT.finditer(text):
        segment = text[start : match.start()].strip()
        if segment:
            yield segment, sequential or bool(re.match(r"^(再|待.+?后|之后)", segment))
            sequential = False
        marker = match.group().lower()
        if marker.startswith(("同时", "并")):
            sequential = False
        elif (
            marker
            in (
                "然后",
                "接着",
                "最后",
                "随后",
                "后由",
                "之后由",
                "后交给",
                "then",
                "and then",
                "→",
                "->",
            )
            or marker.startswith("再")
            or segment.endswith(("完成后", "结束后"))
        ):
            sequential = True
        start = match.end()
    segment = text[start:].strip()
    if segment:
        yield segment, sequential or bool(re.match(r"^(再|待.+?后|之后)", segment))


def local(text, has_file, requested, source):
    """Recognize deterministic compound instructions without sending attachments to an LLM."""
    preview = bool(PREVIEW.match(text))
    text = PREVIEW.sub("", text).strip()
    if not text and preview:
        raise PlanError("请在 /plan 后描述希望执行的任务")
    if MEM.match(text) or text.startswith(("/report", "/memory", "/remember")):
        return None
    if (
        DIAGNOSTIC.search(text)
        and not QUESTION.search(text)
        and not NO_ACTION.search(text)
    ):
        dest = scope(text, requested, source)
        if dest == "auto":
            dest = "all"
        return checked(
            [{"tool": "selftest", "target": n} for n in target_list(dest)]
            + [{"tool": "publish"}],
            False,
            requested,
        )
    if QUESTION.search(text) and not has_file:
        return None
    if NO_ACTION.search(text) and (has_file or SAVE.search(text) or BENCH.search(text)):
        if (
            preview
            or (has_file and SAVE.search(text))
            or (BENCH.search(text) and SAVE.search(text))
        ):
            raise PlanError("指令含排除条件，为避免误执行，请只列出要运行的步骤")
        return None
    parts = list(clauses(text))
    outputs = []
    collectors = []
    explicit = []
    stages = {}
    phase = 0
    for chunk, sequential in parts:
        named = any(
            re.search(p, chunk, re.I)
            or (len(LABELS[n]) > 3 and LABELS[n].casefold() in chunk.casefold())
            for n, p in ALIAS.items()
        )
        target = scope(chunk, "auto", source)
        if named:
            explicit.append(target)
        tools = []
        if has_file:
            if STATS.search(chunk) and not (
                SAVE.search(chunk)
                and re.search(r"统计(?:报告|结果|简报)|分析(?:报告|结果|简报)", chunk)
                and collectors
            ):
                tools.append("analyze")
            if DIGEST.search(chunk) and not REVIEW.search(chunk):
                tools.append("hash")
        else:
            if BENCH.search(chunk):
                tools.append("benchmark")
            if INFO.search(chunk) and (
                "benchmark" not in tools
                or re.search(r"显卡|内存|硬件|磁盘|系统|GPU", chunk, re.I)
            ):
                tools.append("system")
        if REVIEW.search(chunk):
            outputs.append(("verify", target))
        if SAVE.search(chunk) and (
            not REVIEW.search(chunk)
            or SAVE.search(chunk).start() < REVIEW.search(chunk).start()
        ):
            # "汇总数据" on its own is an analysis request.
            if not (has_file and chunk == "汇总数据"):
                outputs.append(("publish", target if not tools or named else "auto"))
        if sequential and tools and collectors:
            phase += 1
        for tool in tools:
            for dest in target_list(target):
                if (tool, dest) not in collectors:
                    collectors.append((tool, dest))
                    stages[tool, dest] = phase
    if not has_file:
        # Preserve the existing joint inspection and single-tool routes.
        if len({t for t, _ in collectors}) < 2 and not (
            outputs and len(set(explicit)) >= 2
        ):
            return None
        if len(parts) < 2 and len(set(explicit)) < 2:
            return None
    if has_file and not collectors and any(t == "publish" for t, _ in outputs):
        collectors = [("analyze", "auto")]
    if has_file and not outputs and len(collectors) == 1 and not preview:
        return None
    if not collectors:
        return None
    if not has_file and ALL_SCOPE.search(text) and not explicit and not outputs:
        collectors = [
            (k, n) for k in dict.fromkeys(k for k, _ in collectors) for n in LABELS
        ]
    if len(set(explicit)) == 1 and explicit[0] in LABELS and not outputs:
        collectors = list(
            dict.fromkeys((k, explicit[0] if n == "auto" else n) for k, n in collectors)
        )
    raw = []
    levels = []
    for k, n in collectors:
        phase = stages.get((k, n), stages.get((k, "auto"), 0))
        previous = max((p for p in levels if p < phase), default=-1)
        deps = [i for i, p in enumerate(levels, 1) if p == previous]
        raw.append(dict(tool=k, target=n, depends=deps))
        levels.append(phase)
    for tool in ("publish", "verify"):
        choices = [n for k, n in outputs if k == tool]
        if choices:
            nonauto = {x for x in choices if x != "auto"}
            if len(nonauto) > 1:
                raise PlanError("同一步骤指定了多个交付位置")
            raw.append(dict(tool=tool, target=next(iter(nonauto), "auto")))
    if len(raw) == 1 and not preview:
        return None
    return checked(raw, has_file, requested)


def model_plan(raw, requested):
    if type(raw) is not dict or set(raw) != {"steps"}:
        raise PlanError("模型无法按已开放的能力规划，请明确设备和检查项目")
    return checked(raw["steps"], False, requested)


def matches(expected, actual):
    """Reject a proposal which silently drops requested work or changes a pinned device."""
    if len(expected) != len(actual):
        return False
    remap = {}
    for index in sorted(
        range(1, len(expected) + 1), key=lambda n: expected[n - 1].target == "auto"
    ):
        req = expected[index - 1]
        match = next(
            (
                i
                for i, x in enumerate(actual, 1)
                if i not in remap.values()
                and x.tool == req.tool
                and req.target in ("auto", x.target)
            ),
            None,
        )
        if match is None:
            return False
        remap[index] = match
    # A well-formed proposal may still violate "first ... then" or serialize parallel work.
    return all(
        {remap[d] for d in row.depends} == set(actual[remap[i] - 1].depends)
        for i, row in enumerate(expected, 1)
    )

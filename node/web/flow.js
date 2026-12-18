"use strict";
// Loaded after the workspace. These functions read the shared UI state on demand.
const openFlows = new Map();
let previewMode = false;

function setPreview(enabled) {
  previewMode = enabled;
  nonce = null;
  $("preview").setAttribute("aria-pressed", String(enabled));
  $("prompt").placeholder = enabled
    ? "描述设备检查、基准测试或文件处理步骤，先查看计划…"
    : "输入任务，或接着之前的对话…";
  $("preview-hint").hidden = !enabled;
}

function modelUsage(t) {
  const u = t.usage;
  if (!u) return "";
  let detail = "未调用模型";
  if (u.requests)
    detail =
      u.requests +
      " 次模型请求 · " +
      (u.tokens == null ? "用量未完整上报" : u.tokens.toLocaleString("zh-CN") + " tokens");
  const calls = u.calls
    .map(
      (c) =>
        "<div><b>" +
        (c.phase === "plan" ? "规划" : "生成") +
        "</b> · " +
        h({ pending: "请求中", returned: "已返回", error: "失败", interrupted: "已中断" }[c.status]) +
        (c.ms != null ? " · " + (c.ms / 1000).toFixed(2) + " 秒" : "") +
        (c.input != null ? " · 输入 " + c.input : "") +
        (c.output != null ? " · 输出 " + c.output : "") +
        (c.total != null ? " · 合计 " + c.total + " tokens" : " · 未知用量") +
        "</div>",
    )
    .join("");
  return '<div class="usage"><div>' + detail + "</div>" + calls + "</div>";
}

function stepTile(t, j) {
  const device = j.worker || j.required;
  const dependency = j.depends.length ? "依赖 " + j.depends.join("、") : "独立执行";
  const marker = { done: "check", failed: "x", blocked: "dot", cancelled: "x" }[j.status];
  const stateText =
    t.status === "review"
      ? "待确认"
      : t.status === "paused" && j.status === "waiting"
        ? "已暂停"
        : statuses[j.status];
  const offline = state.devices.find((d) => d.id === device)?.online === false;
  const status = j.status === "waiting" && offline ? "等待上线" : stateText;
  return (
    '<button data-do="evidence" data-id="' +
    j.id +
    '" class="step-tile ' +
    h(j.status) +
    '" title="查看步骤 ' +
    j.step +
    " · " +
    dependency +
    '">' +
    '<span class="step-head"><i>' +
    (marker ? icon(marker, 13) : j.step) +
    "</i><b>" +
    h(j.label) +
    "</b></span>" +
    '<span class="step-host">' +
    icon(systems[device] ? device : "route", 14) +
    "<span>" +
    h(label(device)) +
    "</span></span>" +
    "<small>" +
    h(status) +
    (j.attempt > 1 ? " · 第 " + j.attempt + " 次" : "") +
    "</small></button>"
  );
}

function flowCard(t) {
  if (t.action !== "workflow" || !t.jobs.length) return "";
  const levels = [],
    depths = {};
  for (const j of t.jobs) {
    const d = j.depends.length ? Math.max(...j.depends.map((n) => depths[n] ?? 0)) + 1 : 0;
    depths[j.step] = d;
    (levels[d] ??= []).push(j);
  }
  const done = t.jobs.filter((j) => j.status === "done").length;
  const graph = levels
    .map((jobs, i) => {
      const phase =
        jobs.length > 1
          ? "并行 × " + jobs.length
          : jobs[0].tool === "publish"
            ? "汇总"
            : jobs[0].tool === "verify"
              ? "复核"
              : "执行";
      return (
        '<div class="stage"><div class="stage-caption">' +
        phase +
        '</div><div class="stage-jobs">' +
        jobs.map((j) => stepTile(t, j)).join("") +
        "</div></div>"
      );
    })
    .join("");
  const failing = t.jobs.filter((j) => j.status === "failed");
  const warning = failing
    .map((j) => '<p class="step-error">步骤 ' + j.step + " · " + h(j.error) + "</p>")
    .join("");
  const control = (op, text, kind) =>
    '<button class="' + kind + '" data-do="' + op + '" data-id="' + t.id + '">' + text + "</button>";
  const active = ["waiting", "running"].includes(t.status);
  const retryable = t.status === "failed" && failing.length && failing.every((j) => j.retries < 4);
  const primary =
    t.status === "review"
      ? control("resume", "确认执行", "primary")
      : t.status === "paused"
        ? control("resume", "继续执行", "primary")
        : active
          ? control("pause", "暂停后续步骤", "neutral")
          : retryable
            ? control("retry", "只重试失败步骤", "primary")
            : "";
  const cancel = !isFinal(t) ? control("cancel", "取消任务", "subtle") : "";
  const actionLine = primary || cancel ? '<div class="plan-buttons">' + primary + cancel + "</div>" : "";
  const tip =
    t.status === "review"
      ? "确认后再派工，可在其他设备上继续。"
      : t.status === "paused"
        ? "已暂停派工。已领取的步骤会完成并保留结果。"
        : t.status === "failed"
          ? "已保留成功步骤。点击失败步骤查看详情。"
          : done === t.jobs.length
            ? "点击步骤查看结果"
            : "完成前置步骤后自动继续";
  const expandedNow = openFlows.has(t.id) ? openFlows.get(t.id) : !isFinal(t) || t.status === "failed";
  return (
    '<section class="flow-box"><button class="flow-heading" data-do="toggle-flow" data-id="' +
    t.id +
    '" aria-expanded="' +
    expandedNow +
    '">' +
    icon("layer", 16) +
    '<b>执行计划</b><span class="flow-n">' +
    done +
    " / " +
    t.jobs.length +
    '</span><span class="space"></span><small>' +
    h(t.planner) +
    "</small>" +
    icon("chevron", 15) +
    "</button>" +
    '<div class="graph" ' +
    (expandedNow ? "" : "hidden") +
    ">" +
    graph +
    warning +
    '<div class="graph-note">' +
    h(tip) +
    "</div></div>" +
    actionLine +
    "</section>"
  );
}

async function showEvidence(id) {
  const step = await rpc("evidence", { id });
  const from = step.depends.length ? "依赖步骤 " + step.depends.join("、") : "可独立执行";
  modal(
    "步骤 " + step.step + " · " + step.title,
    '<div class="evidence"><p><b>' +
      h(label(step.worker)) +
      "</b> · " +
      h(statuses[step.status]) +
      " · " +
      from +
      "</p>" +
      (step.reason ? "<p>" + h(step.reason) + " · 尝试 " + step.attempt + " 次</p>" : "") +
      (step.result
        ? '<div class="markdown">' + markdown(step.result) + "</div>"
        : "<p>暂时没有执行结果。</p>") +
      (step.digest ? '<p class="checksum">SHA-256 · ' + h(step.digest) + "</p>" : "") +
      "</div>",
    '<span class="space"></span><button class="primary" data-do="dismiss">关闭</button>',
  );
}

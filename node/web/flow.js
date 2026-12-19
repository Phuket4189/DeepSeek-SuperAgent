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
        ({ plan: "规划", investigate: "选择核查", diagnose: "诊断建议" }[c.phase] || "生成") +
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

function routingComparison(t) {
  const scored = t.jobs.filter((j) => j.candidates?.length > 1);
  if (!scored.length) return "";
  return (
    '<div class="scoring"><b>可用设备比较</b><small>同一步内按分数从高到低排列。近期超时仅用于调节排序。</small>' +
    scored
      .map(
        (j) =>
          `<div class="score-group">${j.step ? "<span>步骤 " + j.step + " · " + h(j.label) + "</span>" : ""}${j.candidates
            .map((item, n) => {
              const stats = item.history;
              return `<div class="score-line ${n === 0 ? "winner" : ""}">
      <b>${h(label(item.worker))} ${n === 0 ? "· 已选" : ""}</b><strong>${Number(item.score).toFixed(1)} 分</strong>
      <small>${h(item.reason)}${stats && !stats.penalty ? " · 同类记录 " + stats.count + " 次，超时 " + stats.expired + " 次" : ""}</small>
    </div>`;
            })
            .join("")}</div>`,
      )
      .join("") +
    "</div>"
  );
}

let editingNote = null;
function drawNote() {
  const note = state.note;
  const box = $("note-box");
  box.hidden = !note || thread === "new" || state.thread !== thread;
  if (box.hidden) return;
  $("note-text").textContent = note.text || "添加本次项目的要求，只在此对话生效。";
  $("note-text").classList.toggle("empty", !note.text);
  $("note-version").textContent = note.text ? "v" + note.revision + " · " + label(note.source) : "";
}
function editNote() {
  if (!state.note || thread !== state.thread || thread === "new") return;
  editingNote = { thread, revision: state.note.revision };
  modal(
    "本对话约定",
    `<p>同一对话在三台设备上同步。这里只影响本对话的后续模型回答和文档，不改变执行权限，也不会加入其他对话。留空并保存即可清除。</p>
      <textarea rows="5" maxlength="800" id="note-input" aria-label="本对话约定" placeholder="例如：这个项目的验收标准是三端均可运行，报告只写结果和待解决问题。">${h(state.note.text)}</textarea>
      <div id="validation" role="alert"></div>`,
    '<span class="space"></span><button class="neutral" data-do="dismiss">取消</button><button class="primary" data-do="save-note">保存约定</button>',
  );
  $("note-input").focus();
}
async function saveNote() {
  const text = $("note-input").value.trim();
  try {
    await rpc("note", { ...editingNote, text });
  } catch (e) {
    $("validation").textContent = e.message;
    return;
  }
  $("modal").close();
  notify(text ? "本对话约定已同步" : "已清除本对话约定");
  await sync(true);
}

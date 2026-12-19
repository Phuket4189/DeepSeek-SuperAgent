"use strict";

const radar = {
  page: ["watch", "sources", "reviewed"].includes(location.hash.slice(1)) ? location.hash.slice(1) : "",
  seq: 0,
  stamp: 0,
  number: -1,
  data: null,
  busy: false,
  before: null,
};
const modeNames = { auto: "自动准备", observe: "仅观察", off: "暂停" };
const healthNames = {
  healthy: "正常",
  firing: "持续异常",
  suspect: "复查中",
  recovering: "恢复中",
  unknown: "待确认",
};
const reviewNames = {
  noticed: "仅观察",
  preparing: "准备中",
  attention: "待审查",
  accepted: "已采纳",
  dismissed: "已忽略",
};
const kindNames = {
  http: "接口断言",
  service: "服务进程",
  disk: "磁盘",
  python: "版本变更",
  journal: "日志统计",
  terminal: "终端资源",
  folder: "收件目录",
};
function watchLayout() {
  const page = !!radar.page;
  const locked = !page && state.tasks.some((t) => t.action === "watch" && !isFinal(t));
  $("watch-page").hidden = !page;
  $("viewport").hidden = page;
  $("composer-box").hidden = page || locked;
  $("nav-watch").classList.toggle("on", page || locked);
  $("watch-chip").hidden = page || !state.attention?.pending;
  if (page) {
    $("thread-title").textContent = "主动工作";
    $("thread-title").title = "主动工作";
    $("jump").hidden = true;
    $("rename").hidden = true;
    $("thread-action").hidden = true;
    $("note-box").hidden = true;
    document.title = "主动工作 · SuperAgent";
  }
}
function updateBadge(info, changed) {
  if (!info) return;
  state.attention = info;
  const n = info.pending;
  $("watch-count").textContent = n;
  $("watch-count").hidden = !n;
  $("watch-chip").textContent = n + " 条待处理";
  if (radar.number >= 0 && n > radar.number && !radar.page) notify("发现新的待处理事项，已放入主动工作");
  const immediate = radar.number !== n || changed;
  radar.number = n;
  watchLayout();
  if (radar.page && (immediate || Date.now() - radar.stamp > 12000)) refreshWatch();
}
function goWatch(page = "watch", save = true) {
  closePanels();
  radar.page = page;
  radar.before = null;
  radar.seq++;
  radar.busy = false;
  if (save) history.replaceState(null, "", "#" + page);
  $("watch-page").scrollTop = 0;
  watchLayout();
  drawThreads();
  return refreshWatch();
}
function exitWatch() {
  if (!radar.page) return;
  radar.seq++;
  radar.busy = false;
  radar.page = "";
  $("watch-page").hidden = true;
  $("viewport").hidden = false;
  $("composer-box").hidden = false;
}
function caseFlag(x) {
  if (x.resolved) return '<span class="flag recovered">' + icon("check", 13) + "已恢复</span>";
  if (x.exercise) return '<span class="flag test-flag">演练</span>';
  if (x.kind === "folder") return '<span class="flag data-flag">终端收件</span>';
  return '<span class="flag warn-flag">异常信号</span>';
}
function caseRow(x) {
  let note = x.kind === "folder" ? "本地处理 · 原件保留" : "已观察 " + x.hits + " 次";
  if (x.resolved) note += " · " + datetime(x.resolved) + " 恢复";
  if (x.state === "attention") note += x.policy === "model" ? " · DeepSeek 已研判" : " · 已准备草稿";
  return `<button class="case-row" data-do="watch-item" data-id="${h(x.thread)}">
     <span class="signal-glyph ${x.resolved ? "green" : x.kind === "folder" ? "" : "orange"}">${icon(x.kind === "folder" ? "doc" : x.resolved ? "sync" : "pulse", 21)}</span>
     <span class="case-inner"><span class="case-tags">${caseFlag(x)}<small>${h(x.label)} · ${datetime(x.observed)}</small></span>
       <b>${h(x.title)}</b><small>${h(note)}</small></span>
     <span class="case-go">${h(reviewNames[x.state])} ${icon("arrow", 15)}</span></button>`;
}

function sourceRow(s) {
  const reading = s.reading || {};
  const state = s.mode === "off" ? "off" : s.state;
  const name = state === "off" ? "已暂停" : healthNames[state] || "等待";
  const facts = [];
  if (reading.status) facts.push("HTTP " + reading.status);
  if (reading.ms !== undefined) facts.push(reading.ms + " ms");
  if (reading.baseline_samples !== undefined)
    facts.push(
      reading.baseline_samples >= 3
        ? "基线 " + reading.stable_fields + " 个字段"
        : "学习 " + reading.baseline_samples + "/3",
    );
  if (reading.missing !== undefined)
    facts.push("缺失 " + reading.missing + " · 类型变化 " + reading.changed);
  if (reading.total !== undefined) facts.push("近 2 分钟 " + reading.total + " 条");
  if (reading.free_gb !== undefined) facts.push("可用 " + reading.free_gb + " GiB");
  if (reading.load !== undefined) facts.push("CPU " + reading.load + "%");
  if (reading.release) facts.push("版本 " + reading.release.slice(0, 8));
  if (reading.state) facts.push(reading.state);
  if (!facts.length || s.state !== "healthy") facts.push(s.detail);
  const toggles = Object.keys(modeNames).filter((k) => s.kind !== "folder" || k !== "observe");
  return `<div class="sensor-row">
     <div><b>${h(s.label)}</b> <span class="sensor-state ${h(state)}"><i></i>${h(name)}</span>
     <p>${h(s.policy)}</p><small>${h(facts.join(" · "))} · ${s.checked ? datetime(s.checked) : "暂无采样"}</small></div>
     <select aria-label="${h(s.label)}的感知模式" data-sensor="${h(s.id)}" data-rev="${s.revision}">
      ${toggles.map((k) => `<option value="${k}" ${k === s.mode ? "selected" : ""}>${modeNames[k]}</option>`).join("")}
     </select></div>`;
}
function renderSources(data) {
  const categories = [
    ["服务器与部署", ["service", "http", "journal", "python", "disk"]],
    ["终端资源", ["terminal"]],
    ["专用收件目录", ["folder"]],
  ];
  const groups = categories
    .map(([title, kinds]) => {
      const list = data.sources.filter((r) => kinds.includes(r.kind));
      if (!list.length) return "";
      return `<section class="sensor-group"><h3>${h(title)}</h3><div>${list.map(sourceRow).join("")}</div></section>`;
    })
    .join("");
  const releases = (data.releases || [])
    .slice(0, 5)
    .map(
      (r) =>
        `<p>${datetime(r.observed)} · ${h(r.label)} · ${r.checks} 项核查 · ${h({ passed: "全部通过", failed: "出现异常", unknown: "部分不可用" }[r.status])}</p>`,
    )
    .join("");
  const path = state.self === "windows" ? "%USERPROFILE%\\.superagent\\inbox" : "~/.superagent/inbox";
  return `<div class="watch-guide"><b>感知边界</b><p>自动准备会先做只读核查。仅观察会记录事项，等你点“开始核查”。暂停后不再接收该来源的新事件。</p>
      <p>本机收件目录 <code>${h(path)}</code></p><p>只处理 192 KiB 以内的 UTF-8 表格和文本，不递归。会同步文件名、摘要、常用数值列统计，不上传文件正文。</p><p>请求文件以 <code>.task.txt</code> 结尾，整行写“三端工具自测”“服务器状态”或“三端资源”。只匹配内置任务，其他文本不会作为命令执行。</p>
      <p>异常研判模型额度 · 最近 24 小时还可请求 ${data.available ?? 0} / ${data.daily_limit ?? 0} 次。常规检查不调用模型。</p></div>
      ${groups || "<p>尚未登记感知源。</p>"}
      ${releases ? '<section class="sensor-group"><h3>版本复查</h3>' + releases + "</section>" : ""}`;
}
function drawWatch(data) {
  const area = $("watch-page");
  const info = data.summary;
  const items = data.cases;
  const historyPage = radar.page === "reviewed";
  const tabs = [
    ["watch", "待审查", info.pending],
    ["sources", "感知源", info.total],
    ["reviewed", "已处理", null],
  ];
  const warn = data.sources.filter((x) => x.mode !== "off" && x.state === "unknown").length;
  const pending = items.length
    ? items.map(caseRow).join("")
    : `<div class="zero-watch">${icon("sync", 32)}<h3>${historyPage ? "还没有审查记录" : "暂时没有需要你处理的事项"}</h3><p>${historyPage ? "采纳和忽略的记录会保留在这里。" : "环境出现异常或收件目录有新文件时，处理结果会出现在这里。"}</p></div>`;
  const content = `<div class="content sense-content">
    <div class="sense-banner"><div class="radar-glyph">${icon("radar", 29)}</div>
     <div><h2>${info.on_count ? "正在关注 " + info.on_count + " 个来源" : "暂无启用的来源"}</h2>
      <p>${info.incidents ? info.incidents + " 个持续异常 · " : ""}${warn ? warn + " 个来源暂无有效数据 · " : ""}${info.checked ? "最近采样 " + clock(info.checked) : "等待首次采样"}</p></div>
      <button class="icon-btn" data-do="watch-refresh" title="刷新状态" aria-label="刷新状态">${icon("refresh", 17)}</button>
    </div>
    ${data.enabled === false ? '<p class="step-error">感知配置未通过验证，请检查协调服务配置。</p>' : ""}
    <div class="watch-tabs">${tabs.map(([id, title, n]) => `<button aria-pressed="${radar.page === id}" data-do="watch-nav" data-id="${id}">${title}${n == null ? "" : "<small>" + n + "</small>"}</button>`).join("")}</div>
    ${
      radar.page === "sources"
        ? renderSources(data)
        : `<div class="case-list">${pending}</div>
      <div class="watch-pages">${radar.before ? '<button data-do="watch-first" class="subtle">回到最新</button>' : ""}${data.more ? '<button class="subtle" data-do="watch-next">较早事项</button>' : ""}</div>
      <p class="watch-foot">采纳只会保存到你的成果库。不会部署代码、重启业务或向他人发送消息。</p>`
    }</div>`;
  const pos = area.scrollTop;
  if (!area.contains(document.activeElement) || document.activeElement.tagName !== "SELECT") {
    area.innerHTML = content;
    area.scrollTop = pos;
  }
}
async function refreshWatch() {
  if (!radar.page || radar.busy) return;
  const seq = ++radar.seq;
  radar.busy = true;
  try {
    const info = await rpc("watch", { history: radar.page === "reviewed", before: radar.before });
    if (seq !== radar.seq || !radar.page) return;
    radar.stamp = Date.now();
    radar.data = info;
    drawWatch(info);
  } catch (e) {
    if (seq === radar.seq) notify(e.message);
  } finally {
    if (seq === radar.seq) radar.busy = false;
  }
}
async function changeSource(el) {
  el.disabled = true;
  try {
    await rpc("sense_mode", {
      source: el.dataset.sensor,
      mode: el.value,
      revision: Number(el.dataset.rev),
    });
    notify("感知设置已同步");
  } catch (e) {
    notify(e.message);
  } finally {
    el.disabled = false;
    el.blur();
    radar.stamp = 0;
    await refreshWatch();
    sync(true);
  }
}

function watchTask(t) {
  const a = t.observation;
  const flag = caseFlag(a);
  const open = reviewNames[a.state];
  const final = ["accepted", "dismissed"].includes(a.state);
  const decide = (key, name, kind) =>
    `<button data-do="watch-decide" data-choice="${key}" data-rev="${a.revision}" data-id="${t.id}" class="${kind}">${name}</button>`;
  const running = a.state === "preparing";
  const approve = a.state === "attention" ? decide("accept", "采纳到成果库", "primary") : "";
  const retry =
    a.enabled && (a.kind !== "folder" || a.state === "noticed") && a.attempts < 3 && !running
      ? decide("prepare", a.state === "noticed" ? "开始核查" : "重新核查", "neutral")
      : "";
  const explanation =
    a.kind === "folder"
      ? "终端已在专用目录完成本地处理。"
      : "累计 " + a.hits + " 次异常" + (a.resolved ? " · " + datetime(a.resolved) + " 已恢复" : "");
  const ready = final
    ? `<p class="decision-meta">${h(open)} · ${h(label(a.reviewed_by))} · ${datetime(a.reviewed_at)}</p>`
    : `<div class="decision-actions">${approve}${retry}<button data-do="watch-decide" data-choice="dismiss" data-rev="${a.revision}" data-id="${t.id}" class="subtle">${running ? "停止处理" : "忽略"}</button></div>`;
  const download = t.jobs.find((j) => j.artifact);
  const report = download
    ? `<button class="artifact" data-do="download" data-id="${download.id}">${icon("download")}下载已采纳报告</button>`
    : "";
  const text = t.output
    ? markdown(t.output)
    : running
      ? "<p>正在独立取证并准备草稿…</p>"
      : "<p>此来源只记录事件。选择开始核查后才会准备草稿。</p>";
  return `<article class="proactive">
     <button class="subtle back-sense" data-do="watch-nav" data-id="${final ? "reviewed" : "watch"}">${icon("back", 15)} 主动工作</button>
     <div class="case-tags">${flag}<span>${h(a.label)}</span><small>${datetime(a.observed)} · #${t.id}</small></div>
     <h2>${h(t.text)}</h2><p class="decision-meta">${h(explanation)} · ${h(open)}</p>
     <details class="route-detail" data-task="${t.id}" ${expanded.has(t.id) ? "open" : ""}><summary>${icon("pulse", 14)}查看处理过程${icon("chevron", 13)}</summary><div class="trace-body">${modelUsage(t)}${trace(t)}</div></details>
     <div class="draft-output markdown">${text}</div>${report}
     <div class="decision-zone">${ready}<p>只做内部审查，不会改动原件或生产环境。</p></div></article>`;
}

async function watchAction(btn) {
  const op = btn.dataset.do;
  if (op === "watch-nav") return goWatch(btn.dataset.id || "watch");
  if (op === "watch-refresh") return refreshWatch();
  if (op === "watch-item") {
    archived = false;
    $("find").value = "";
    selectThread(btn.dataset.id);
    return;
  }
  if (op === "watch-first" || op === "watch-next") {
    radar.before = op === "watch-next" ? radar.data.cases.at(-1)?.id : null;
    $("watch-page").scrollTop = 0;
    return refreshWatch();
  }
  if (op === "watch-decide") {
    btn.disabled = true;
    try {
      const decision = btn.dataset.choice;
      await rpc("decide", { id: Number(btn.dataset.id), revision: Number(btn.dataset.rev), decision });
      notify(
        { accept: "已采纳到成果库，没有外发", dismiss: "已忽略该事项", prepare: "已安排核查" }[decision],
      );
    } finally {
      btn.disabled = false;
      await sync(true);
    }
  }
}

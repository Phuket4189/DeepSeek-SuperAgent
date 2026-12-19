"use strict";
const $ = (id) => document.getElementById(id);
const h = (s) =>
  String(s ?? "").replace(
    /[&<>"']/g,
    (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c],
  );
const paths = {
  radar: "M12 2a10 10 0 1 0 10 10M12 6a6 6 0 1 0 6 6M12 12l8-8M13 12a1 1 0 1 1-2 0 1 1 0 1 1 2 0",
  pulse: "M2 12h5l3-9 4 18 3-9h5",
  folder: "M3 18V6a2 2 0 0 1 2-2h5l3 3h6a2 2 0 0 1 2 2v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2ZM3 10h18",
  chart: "M4 3v17h17M9 15v-5m5 5V5m5 10V8",
  yes: "M7 10v10H3V10zM7 10l4-5V3a2 2 0 0 1 3 2v4h5a2 2 0 0 1 2 2l-1.5 7.5A2 2 0 0 1 17.5 20H7",
  no: "M7 14V4H3v10zM7 14l4 5v2a2 2 0 0 0 3-2v-4h5a2 2 0 0 0 2-2l-1.5-7.5A2 2 0 0 0 17.5 4H7",
  plus: "M12 5v14M5 12h14",
  x: "M6 6l12 12M18 6 6 18",
  search: "M20 20l-4-4M18 10.5a7.5 7.5 0 1 1-15 0 7.5 7.5 0 1 1 15 0Z",
  menu: "M3 6h18M3 12h18M3 18h18",
  panel: "M5 4h14a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2ZM15 4v16",
  help: "M22 12a10 10 0 1 1-20 0 10 10 0 1 1 20 0ZM9 9a3 3 0 1 1 6 0c0 2-3 2.3-3 4.8M12 17h.01",
  clip: "m20 12-8.2 8.2a5.5 5.5 0 1 1-7.8-7.8L13.2 3a3.8 3.8 0 1 1 5.4 5.4l-9.2 9.2a2 2 0 0 1-2.8-2.8l8.8-8.7",
  route: "M5 18h3c5 0 3-12 8-12h4M17 3l3 3-3 3M5 6h3c3 0 3 4 4 6M14 16c1 2 2 2 3 2h3M17 15l3 3-3 3",
  chevron: "M6 9l6 6 6-6",
  send: "M12 20V4M5 11l7-7 7 7",
  down: "M12 4v16M5 13l7 7 7-7",
  chat: "M4 17a2 2 0 0 1-1-2V6a2 2 0 0 1 2-2h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H9l-5 3v-4Z",
  archive: "M3 4h18v5H3zM5 9v11h14V9M10 13h4",
  back: "M9 5l-6 6 6 6M3 11h12a6 6 0 0 1 6 6v2",
  mac: "M5 5h14v11H5zM2 19h20M3 19l2-3M21 19l-2-3",
  windows: "M3 5l8-1v7H3zM14 3.7 21 3v8h-7ZM3 14h8v6l-8-1ZM14 14h7v7l-7-.7Z",
  linux:
    "M4 4h16a1 1 0 0 1 1 1v5H3V5a1 1 0 0 1 1-1ZM3 14h18v5a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1ZM6 7h.2M6 17h.2M10 7h1M10 17h1",
  cpu: "M5 5h14v14H5zM9 9h6v6H9zM9 2v3m6-3v3M9 19v3m6-3v3M2 9h3m-3 6h3m14-6h3m-3 6h3",
  layer: "M12 3l10 5-10 5L2 8zM2 12l10 5 10-5M2 16l10 5 10-5",
  doc: "M6 3h8l5 5v13H5V3h1ZM14 3v6h5M9 13h6M9 17h4",
  more: "M5 12h.1M12 12h.1M19 12h.1",
  edit: "M4 20l4-1L21 6l-3-3L5 16zM14 7l3 3",
  copy: "M9 9h11v12H9zM15 6V3H4v12h2",
  check: "M4 12l5 5L20 6",
  arrow: "M5 12h14M13 6l6 6-6 6",
  download: "M12 3v12M7 10l5 5 5-5M4 15v5h16v-5",
  memory: "M5 4h15v16H5V4ZM4 8h3M4 12h3M4 16h3M11 8h5M11 12h4",
  bolt: "M13 2 4 14h7l-1 8 10-12h-8z",
  refresh: "M20 10a8 8 0 1 0 0 5M20 4v6h-6",
  dot: "M5 12h14",
  sync: "M3 12a9 9 0 1 1 18 0 9 9 0 1 1-18 0ZM8 12l3 3 5-6",
};
const icon = (name, size = 18) =>
  '<svg aria-hidden="true" width="' +
  size +
  '" height="' +
  size +
  '" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round"><path d="' +
  (paths[name] || paths.chat) +
  '"/></svg>';
document.querySelectorAll("[data-icon]").forEach((el) => (el.innerHTML = icon(el.dataset.icon)));
if (!/Mac|iPhone|iPad/.test(navigator.platform)) $("hotkey").textContent = "Ctrl K";
const statuses = {
  noticed: "仅观察",
  preparing: "准备中",
  attention: "待审查",
  review: "待确认",
  paused: "已暂停",
  blocked: "等待前序",
  assigned: "已派工",
  pending: "排队中",
  planning: "规划中",
  waiting: "等待设备",
  running: "执行中",
  done: "已完成",
  failed: "失败",
  cancelled: "已取消",
};
const actions = {
  watch: "环境感知",
  chat: "对话",
  system: "设备检查",
  benchmark: "基准测试",
  document: "生成文档",
  analyze: "附件分析",
  hash: "文件校验",
  recall: "共享记忆",
  remember: "共享记忆",
  report: "协作报告",
  workflow: "分步协作",
};
const systems = { mac: "macOS", windows: "Windows", linux: "Linux" };
const roles = {
  ...systems,
  hub: "协调服务",
  observer: "环境感知",
  merge: "汇总设备",
  auto: "自动分配",
  gpu: "独立显卡",
  all: "全部设备",
  remote: "其他设备",
};
const starters = [
  [
    "layer",
    "跨端任务接力",
    "请检查 Windows 显卡，在 Linux 跑 CPU 基准测试，最后在 Mac 保存为 Markdown 报告。",
  ],
  ["cpu", "三端工具自测", "/selftest"],
  ["doc", "生成项目简报", "根据共享记忆，生成一份简短的项目介绍文档，保存为 Markdown 文件"],
  ["bolt", "生成联合巡检报告", "请给三台电脑做一次硬件和性能巡检，汇总生成一份 Markdown 报告。"],
];
let token = document.querySelector('meta[name="session"]').content;
let state = { devices: [], memories: [], threads: [], tasks: [], active: [] };
let thread = /^#(new|main|[0-9a-f]{16})$/.test(location.hash) ? location.hash.slice(1) : "";
let rev = "",
  archived = false,
  loading = false,
  connected = false,
  sending = false,
  queued = false;
let originalMemory = "",
  originalThread = null;
let attachment = null,
  nonce = null,
  generation = 0,
  toastHandle = 0,
  forceBottom = true;
let previous = [],
  older = false,
  loadingOlder = false,
  previewTarget = "";
const expanded = new Set();
const isFinal = (t) => ["done", "failed", "cancelled"].includes(t.status);
const label = (id) => state.devices.find((n) => n.id === id)?.name || roles[id] || id;
const datetime = (ts) =>
  new Date(ts * 1000).toLocaleString("zh-CN", {
    month: "numeric",
    day: "numeric",
    hour: "2-digit",
    minute: "2-digit",
    hour12: false,
  });
const clock = (ts) =>
  new Date(ts * 1000).toLocaleTimeString("zh-CN", {
    hour: "2-digit",
    minute: "2-digit",
    second: "2-digit",
    hour12: false,
  });
function notify(text) {
  $("toast").textContent = text;
  $("toast").hidden = false;
  clearTimeout(toastHandle);
  toastHandle = setTimeout(() => ($("toast").hidden = true), 3600);
}

async function rpc(op, data = {}, retry = true) {
  const res = await fetch("/rpc", {
    method: "POST",
    headers: { "Content-Type": "application/json", "X-SuperAgent": token },
    body: JSON.stringify({ op, data }),
    signal: AbortSignal.timeout(20000),
  });
  if (res.status === 403 && retry) {
    const page = await fetch("/", { cache: "no-store" });
    const doc = new DOMParser().parseFromString(await page.text(), "text/html");
    token = doc.querySelector('meta[name="session"]').content;
    return rpc(op, data, false);
  }
  if (res.status === 403) throw new Error("本地会话已更新，请刷新页面");
  const result = await res.json();
  if (!res.ok) throw new Error(result.error || "请求失败");
  return result;
}

function showConnection(ok, problem = "") {
  const changed = connected !== ok;
  connected = ok;
  $("offline").hidden = ok;
  $("offline").textContent = problem;
  $("sync").className = ok ? "ok" : "";
  $("sync").innerHTML = ok ? icon("sync", 15) + "已同步" : "<i></i>正在重连";
  if (changed) refreshSend();
}
function nearBottom() {
  const v = $("viewport");
  return v.scrollHeight - v.clientHeight - v.scrollTop < 90;
}
function toBottom() {
  const v = $("viewport");
  v.scrollTop = v.scrollHeight;
  $("jump").hidden = true;
}

async function sync(force = false) {
  if (force) rev = "";
  if (loading) {
    queued = true;
    return;
  }
  const g = generation,
    version = rev;
  loading = true;
  try {
    const result = await rpc("state", { thread, version, archived });
    if (g !== generation) return;
    const sticky = forceBottom || nearBottom();
    showConnection(true);
    const oldDevices = state.devices.map((n) => n.online).join();
    if (result.tasks) {
      state = result;
      thread = result.thread;
      rev = result.version;
      if (previous.length) {
        const oldest = result.tasks[0]?.id ?? Infinity;
        previous = previous.filter((x) => x.id < oldest);
      }
      drawThreads();
      drawMemories();
      drawNote();
      drawQueue();
      drawMessages();
      drawTitle();
      $("model-label").textContent = result.model;
    } else {
      state.devices = result.devices;
      if (oldDevices !== result.devices.map((n) => n.online).join()) drawMessages();
    }
    drawDevices();
    updateBadge(result.attention, !!result.tasks);
    const watchCase = state.tasks.some((t) => t.action === "watch");
    if (watchCase && forceBottom) $("viewport").scrollTop = 0;
    if (sticky && !watchCase && !radar.page) toBottom();
    forceBottom = false;
  } catch (e) {
    if (g !== generation) return;
    if (e.message === "会话不存在") {
      selectThread("new");
      return;
    }
    showConnection(false, "暂时无法连接协调服务。已显示上次同步的内容，正在自动重连。");
  } finally {
    loading = false;
    if (queued) {
      queued = false;
      queueMicrotask(() => sync(true));
    }
  }
}

function selectThread(id, save = true) {
  if (["watch", "sources", "reviewed"].includes(id)) {
    goWatch(id, save);
    return;
  }
  exitWatch();
  if (id !== thread) nonce = null;
  thread = id;
  rev = "";
  previous = [];
  older = false;
  expanded.clear();
  forceBottom = true;
  generation++;
  if (save) history.replaceState(null, "", id ? "#" + id : location.pathname);
  closePanels();
  if (id === "new") {
    state.tasks = [];
    state.more = false;
    drawTitle();
    drawMessages();
    drawThreads();
    $("target").value = "auto";
    watchLayout();
  }
  sync(true);
}
function closePanels() {
  $("shell").classList.remove("open-nav", "open-side");
}
function drawTitle() {
  const t = state.threads.find((t) => t.id === thread);
  $("thread-title").textContent =
    t?.title || (thread === "new" ? "新对话" : state.tasks[0]?.text || "共享对话");
  $("thread-title").title = $("thread-title").textContent;
  $("thread-action").hidden = !t;
  $("rename").hidden = !t;
  $("thread-action").innerHTML = icon(t?.archived ? "back" : "archive", 16);
  $("thread-action").title = t?.archived ? "恢复对话" : "归档此对话";
  $("thread-action").setAttribute("aria-label", $("thread-action").title);
  document.title = $("thread-title").textContent.slice(0, 32) + " · SuperAgent";
}
function drawThreads() {
  const q = $("find").value.trim().toLowerCase();
  $("threads-label").textContent = archived ? "已归档" : "最近对话";
  $("archive-switch").textContent = archived ? "返回列表" : "已归档";
  const threads = state.threads.filter((t) => t.title.toLowerCase().includes(q));
  $("threads").innerHTML =
    threads
      .map(
        (t) =>
          '<button data-do="thread" data-id="' +
          h(t.id) +
          '" class="thread ' +
          (!radar.page && t.id === thread ? "selected" : "") +
          '" title="' +
          h(t.title) +
          " · " +
          datetime(t.updated) +
          '">' +
          icon("chat", 16) +
          "<span>" +
          h(t.title) +
          "</span>" +
          (t.active ? '<i class="live"></i>' : "") +
          "</button>",
      )
      .join("") ||
    '<p class="muted empty-note">' +
      (q ? "没有匹配的对话" : archived ? "暂无归档" : "新对话会出现在这里") +
      "</p>";
}
function drawDevices() {
  const n = state.devices.filter((d) => d.online).length;
  $("count").textContent = n + " / " + state.devices.length + " 在线";
  const me = state.devices.find((d) => d.id === state.self);
  $("local").innerHTML =
    '<span class="local-icon">' +
    icon(state.self, 19) +
    "</span><div><b>" +
    h(me?.name) +
    "</b><small>当前终端 · " +
    h(systems[state.self]) +
    "</small></div>";
  const opts = [
    ["auto", "自动分配"],
    ["remote", "其他设备"],
    ["all", "全部设备"],
    ...state.devices.map((d) => [d.id, d.name + (d.online ? "" : " · 离线")]),
  ];
  const key = JSON.stringify(opts);
  if (previewTarget !== key) {
    previewTarget = key;
    const prev = $("target").value;
    $("target").innerHTML = opts
      .map(([v, t]) => '<option value="' + h(v) + '">' + h(t) + "</option>")
      .join("");
    $("target").value = prev || "auto";
  }
  let el = $("devices");
  for (const d of state.devices) {
    let item = $("device-" + d.id);
    if (!item) {
      item = document.createElement("button");
      item.className = "device";
      item.dataset.do = "choose";
      item.id = "device-" + d.id;
      item.dataset.id = d.id;
      el.append(item);
    }
    const text = d.online ? (d.active ? "执行 #" + d.active : "在线") : "离线";
    item.title = "让 " + d.name + " 执行下一项任务" + (d.online ? "" : "（上线后执行）");
    item.setAttribute("aria-pressed", String($("target").value === d.id));
    const spec = d.cores ? d.cores + " 核 · " + (d.ram_mb / 1024).toFixed(1) + " GiB" : "尚无硬件信息";
    item.innerHTML =
      '<div class="device-title"><span class="device-icon ' +
      h(d.id) +
      '">' +
      icon(d.id, 19) +
      "</span><div><b>" +
      h(d.name) +
      "</b><small>" +
      systems[d.id] +
      (d.id === state.self ? " · 本机" : "") +
      "</small></div>" +
      '<span class="status ' +
      (d.online ? (d.active ? "busy" : "online") : "") +
      '"><i></i>' +
      text +
      "</span></div>" +
      '<div class="device-details"><span>' +
      spec +
      "</span><span>" +
      (d.online ? "CPU " + Math.round(d.load || 0) + "%" : "—") +
      "</span></div>" +
      '<meter min="0" max="100" value="' +
      (d.online ? Number(d.load) || 0 : 0) +
      '" aria-label="CPU 负载"></meter>' +
      (d.gpu
        ? '<div class="gpu" title="' +
          h(d.gpu) +
          '">' +
          icon("cpu", 13) +
          h(
            d.gpu
              .replace("NVIDIA GeForce ", "")
              .replace(" Laptop GPU", "")
              .replace(/, (\d+) MiB/, (_, n) => " · " + Number((n / 1024).toFixed(1)) + " GiB"),
          ) +
          "</div>"
        : "");
  }
}
function drawMemories() {
  $("mem-count").textContent = String(state.memories.length);
  $("memories").innerHTML =
    state.memories
      .map(
        (m) =>
          '<button class="mem" data-do="edit-memory" data-id="' +
          m.id +
          '" title="编辑共享记忆"><span>' +
          h(m.text) +
          "</span><small>" +
          h(label(m.source)) +
          " · " +
          datetime(m.updated) +
          icon("edit", 13) +
          "</small></button>",
      )
      .join("") ||
    '<button class="empty-memory" data-do="add-memory">' +
      icon("memory", 18) +
      "添加第一条记忆</button>";
}
function drawQueue() {
  $("queue-box").hidden = !state.active.length;
  $("queue-count").textContent = state.active.length;
  $("queue").innerHTML = state.active
    .map(
      (t) =>
        '<button class="queued" data-do="thread" data-id="' +
        h(t.thread) +
        '"><i class="live"></i><span>' +
        h(t.text) +
        "</span><small>" +
        statuses[t.status] +
        "</small></button>",
    )
    .join("");
}

function inline(s) {
  return h(s)
    .replace(/\x60([^\x60\n]+)\x60/g, "<code>$1</code>")
    .replace(/\*\*([^*\n]+)\*\*/g, "<strong>$1</strong>");
}
// A limited Markdown renderer. User and model text is escaped before formatting.
function markdown(s) {
  const lines = s.replace(/\r\n?/g, "\n").split("\n");
  let out = "";
  const cells = (l) =>
    l
      .trim()
      .replace(/^\||\|$/g, "")
      .split("|")
      .map((t) => t.trim());
  for (let i = 0; i < lines.length;) {
    const line = lines[i++];
    if (/^\s*(\x60{3}|~~~)/.test(line)) {
      const block = [];
      while (i < lines.length && !/^\s*(\x60{3}|~~~)/.test(lines[i])) block.push(lines[i++]);
      i++;
      out += "<pre><code>" + h(block.join("\n")) + "</code></pre>";
      continue;
    }
    if (/^\s*\|/.test(line) && /^\s*\|?[\s:|-]*---[\s:|-]*$/.test(lines[i] || "")) {
      i++;
      out +=
        '<div class="table-wrap"><table><thead><tr>' +
        cells(line)
          .map((c) => "<th>" + inline(c) + "</th>")
          .join("") +
        "</tr></thead><tbody>";
      while (i < lines.length && /^\s*\|/.test(lines[i]))
        out +=
          "<tr>" +
          cells(lines[i++])
            .map((c) => "<td>" + inline(c) + "</td>")
            .join("") +
          "</tr>";
      out += "</tbody></table></div>";
      continue;
    }
    const m = line.match(/^(#{1,5})\s+(.+)$/);
    if (m) {
      out += "<h3>" + inline(m[2]) + "</h3>";
      continue;
    }
    if (/^\s*[-*+]\s/.test(line)) {
      out += '<div class="bullet">' + inline(line.replace(/^\s*[-*+]\s+/, "")) + "</div>";
      continue;
    }
    if (/^\s*---+\s*$/.test(line)) {
      out += "<hr>";
      continue;
    }
    if (line.trim()) out += "<p>" + inline(line) + "</p>";
    else if (out && !out.endsWith('<div class="para"></div>')) out += '<div class="para"></div>';
  }
  return out;
}

function illustration() {
  return (
    '<svg class="hero" viewBox="0 0 260 108" fill="none" aria-hidden="true">' +
    '<defs><linearGradient id="plate" x1="0" y1="0" x2="1" y2="1"><stop stop-color="#869fff"/><stop offset="1" stop-color="#5141cc"/></linearGradient><linearGradient id="face" x1=".18" y1="0" x2=".8" y2=".96"><stop stop-color="#f3f5ff"/><stop offset="1" stop-color="#c0caff"/></linearGradient></defs>' +
    '<g stroke="#c9ceff" stroke-width="1.5" stroke-linejoin="round"><path d="M4 60h39l16-16h43M157 44h40l18-18h35M158 67h36l18 18h37M17 89h38l19-19h30" stroke-dasharray="4 4"/>' +
    '<rect x="34" y="49" width="22" height="22" rx="7" fill="white"/><rect x="200" y="15" width="22" height="22" rx="7" fill="white"/><rect x="202" y="73" width="22" height="22" rx="7" fill="white"/>' +
    '<circle cx="63" cy="81" r="3.5" fill="#838cf4" stroke="white"/><circle cx="185" cy="44" r="3.5" fill="#838cf4" stroke="white"/>' +
    '<path d="M42 60h6M45 57v6M208 26h6M211 23v6M210 84h6M213 81v6" stroke="#818ef6" stroke-linecap="round"/></g>' +
    '<g stroke-linejoin="round"><path d="M87 62 130 40 173 62v7q0 4-5 6l-32 17q-6 3-12 0L93 76q-6-3-6-7Z" fill="url(#face)" stroke="#b6beff"/>' +
    '<path d="M90 59l34-17q6-3 12 0l34 17q6 4 0 8l-34 17q-6 3-12 0L90 67q-6-4 0-8Z" fill="#e7eaff" stroke="#ccd2ff"/>' +
    '<path d="M87 48l43-22 43 22v7q0 4-5 6l-32 17q-6 3-12 0L93 62q-6-3-6-7Z" fill="url(#face)" stroke="#a6aefa"/>' +
    '<path d="M90 45l34-17q6-3 12 0l34 17q6 4 0 8l-34 17q-6 3-12 0L90 53q-6-4 0-8Z" fill="#f6f7ff" stroke="#c5ceff"/>' +
    '<path d="M87 35l43-22 43 22v7q0 4-5 6l-32 17q-6 3-12 0L93 49q-6-3-6-7Z" fill="#5552d4" stroke="#5653d2"/>' +
    '<path d="M90 30l34-17q6-3 12 0l34 17q6 4 0 8l-34 17q-6 3-12 0L90 38q-6-4 0-8Z" fill="url(#plate)" stroke="#939bfa"/>' +
    '<path d="M130 20c2 9 5 11 22 14-16 2-20 5-22 14-3-9-6-12-22-14 16-3 19-5 22-14" fill="#fff"/><circle cx="145" cy="26" r="2" fill="#e5eaff"/></g></svg>'
  );
}
function welcome() {
  return (
    '<div class="welcome">' +
    illustration() +
    "<h2>想完成什么任务？</h2><p>告诉我你的目标，我会选择合适的设备来执行。</p>" +
    '<div class="starters">' +
    starters
      .map(
        ([ic, title], i) =>
          '<button data-do="starter" data-id="' +
          i +
          '">' +
          '<span class="starter-icon s' +
          i +
          '">' +
          icon(ic, 18) +
          "</span><span>" +
          h(title) +
          "</span>" +
          icon("arrow", 15) +
          "</button>",
      )
      .join("") +
    "</div></div>"
  );
}
function trace(t) {
  return (
    '<ol class="trace">' +
    t.events
      .map(
        (e) =>
          "<li><time>" +
          clock(e.ts) +
          "</time><b>" +
          h(label(e.device)) +
          "</b><span>" +
          h(e.detail) +
          "</span></li>",
      )
      .join("") +
    "</ol>"
  );
}
function routeDetails(t) {
  const workers = [
    ...new Set(t.jobs.filter((j) => j.required !== "merge").map((j) => j.worker || j.required)),
  ];
  const destination =
    (t.status === "review" ? "计划待确认" : workers.map(label).join("、")) ||
    (!isFinal(t) ? "正在路由" : "协调服务");
  const complete = t.status === "done";
  return (
    '<details class="route-detail" data-task="' +
    t.id +
    '" ' +
    (expanded.has(t.id) ? "open" : "") +
    ">" +
    '<summary><span class="route-icon ' +
    (complete ? "success" : "") +
    '">' +
    icon(complete ? "check" : "route", 13) +
    "</span>" +
    "<span>" +
    h(destination) +
    '</span><span class="r-status ' +
    h(t.status) +
    '">' +
    statuses[t.status] +
    "</span>" +
    icon("chevron", 14) +
    "</summary>" +
    '<div class="trace-body"><div class="trace-title">任务 #' +
    t.id +
    " · " +
    h(actions[t.action] || "规划") +
    " · " +
    h(t.planner || "等待路由") +
    "</div>" +
    modelUsage(t) +
    routingComparison(t) +
    trace(t) +
    "</div></details>"
  );
}
function taskCard(t) {
  if (t.action === "watch" && t.observation) return watchTask(t);
  const pending = t.jobs.filter((j) => j.status === "waiting").map((j) => label(j.required));
  let hint =
    t.status === "pending"
      ? "正在等待前一轮对话完成"
      : t.status === "planning"
        ? "正在分析任务并选择设备"
        : pending.length
          ? "正在等待可用设备 · " + pending.join("、")
          : "终端正在执行";
  const tasks = t.jobs
    .filter((j) => j.artifact)
    .map(
      (j) =>
        '<button data-do="download" data-id="' +
        j.id +
        '" class="artifact" title="SHA-256 · ' +
        h(j.digest) +
        '">' +
        "<span>" +
        icon("doc", 20) +
        "</span><span><b>" +
        h(j.artifact) +
        "</b><small>" +
        h(label(j.worker)) +
        " · 已校验 SHA-256</small></span>" +
        icon("download", 18) +
        "</button>",
    )
    .join("");
  return (
    '<article class="exchange"><div class="user-head">' +
    h(label(t.source)) +
    "<span>·</span>" +
    datetime(t.created) +
    '</div><div class="question">' +
    h(t.text) +
    (t.filename ? '<span class="file-tag">' + icon("clip", 14) + h(t.filename) + "</span>" : "") +
    "</div>" +
    '<div class="response"><img width="29" height="29" src="/logo.svg" alt="SuperAgent"><div class="answer">' +
    routeDetails(t) +
    flowCard(t) +
    (t.output
      ? '<div class="markdown ' +
        (t.status === "failed" ? "failure" : "") +
        '">' +
        markdown(t.output) +
        "</div>"
      : "") +
    (!isFinal(t) && t.action !== "workflow"
      ? '<div class="pending"><i class="live"></i>' +
        h(hint) +
        '<button class="subtle" data-do="cancel" data-id="' +
        t.id +
        '">取消任务</button></div>'
      : "") +
    tasks +
    '<div class="message-actions">' +
    (t.output
      ? '<button class="icon-btn" data-do="copy" aria-label="复制回复" title="复制回复" data-id="' +
        t.id +
        '">' +
        icon("copy", 15) +
        "</button>"
      : "") +
    (t.status === "done" && t.output.length <= 400 && t.action !== "remember" && !t.filename
      ? '<button class="icon-btn" data-do="pin" aria-label="保存为共享记忆" title="保存为共享记忆" data-id="' +
        t.id +
        '">' +
        icon("memory", 16) +
        "</button>"
      : "") +
    (isFinal(t) && !t.filename
      ? '<button class="icon-btn" data-do="reuse" aria-label="将问题放回输入框" title="将问题放回输入框" data-id="' +
        t.id +
        '">' +
        icon("refresh", 15) +
        "</button>"
      : "") +
    catalogActions(t) +
    "</div></div></div></article>"
  );
}
function allTasks() {
  return [...previous, ...state.tasks];
}
function drawMessages() {
  const tasks = allTasks();
  $("messages").classList.toggle("blank", !tasks.length);
  $("messages").innerHTML = tasks.length
    ? ((previous.length ? older : state.more)
        ? '<button data-do="earlier" class="earlier subtle">查看更早的对话</button>'
        : "") + tasks.map(taskCard).join("")
    : welcome();
  $("messages")
    .querySelectorAll("details")
    .forEach((details) =>
      details.addEventListener("toggle", () => {
        if (!details.isConnected) return;
        if (details.open) expanded.add(+details.dataset.task);
        else expanded.delete(+details.dataset.task);
      }),
    );
}
async function earlier() {
  if (loadingOlder) return;
  loadingOlder = true;
  try {
    const id = thread,
      before = allTasks()[0].id;
    const res = await rpc("state", { thread, before, archived });
    if (id !== thread) return;
    const v = $("viewport"),
      delta = v.scrollHeight - v.scrollTop;
    previous = [...res.tasks, ...previous];
    older = res.more;
    drawMessages();
    v.scrollTop = v.scrollHeight - delta;
  } finally {
    loadingOlder = false;
  }
}

function modal(title, body, actions = "") {
  $("modal").classList.remove("wide");
  $("modal-title").textContent = title;
  $("modal-body").innerHTML = body;
  $("modal-actions").innerHTML = actions;
  if (!$("modal").open) $("modal").showModal();
}
function editMemory(memory) {
  originalMemory = memory?.text || "";
  const id = memory?.id || "";
  modal(
    id ? "编辑共享记忆" : "添加共享记忆",
    '<p>所有对话生成回答和文档时都会使用这条记忆。请勿存储密码或密钥。</p><textarea id="memory-text" aria-label="记忆内容" maxlength="400" rows="5" placeholder="例如：写项目周报时，先列出结论和风险。">' +
      h(memory?.text || "") +
      '</textarea><div id="validation" role="alert"></div>',
    (id ? '<button class="danger" data-do="remove-memory" data-id="' + id + '">删除</button>' : "") +
      '<span class="space"></span><button class="neutral" data-do="dismiss">取消</button><button class="primary" data-do="save-memory" data-id="' +
      id +
      '">保存</button>',
  );
  $("memory-text").focus();
}
function refreshSend() {
  $("send").disabled = !connected || sending || (!attachment && !$("prompt").value.trim());
  $("chars").textContent = $("prompt").value.length > 7000 ? $("prompt").value.length + "/8000" : "";
}
function resizeInput() {
  const input = $("prompt");
  input.rows = 2;
  const line = parseFloat(getComputedStyle(input).lineHeight) || 24;
  input.rows = Math.min(8, Math.max(2, Math.round(input.scrollHeight / line)));
  refreshSend();
}
function fill(s) {
  $("prompt").value = s;
  nonce = null;
  resizeInput();
  $("prompt").focus();
}
function showFile(item) {
  attachment = item;
  nonce = null;
  $("attachment").hidden = !item;
  $("attachment").innerHTML = item
    ? icon("doc", 16) +
      h(item.name) +
      '<button type="button" class="icon-btn" data-do="remove-file" aria-label="移除附件">' +
      icon("x", 14) +
      "</button>"
    : "";
  $("foot-hint").textContent = item
    ? "附件由终端处理，可同时统计、校验和生成报告"
    : "Enter 发送 · Shift + Enter 换行";
  refreshSend();
}
async function readInput(file) {
  if (!file) return;
  if (file.size > 192 * 1024 || !/\.(csv|tsv|json|md|log|txt)$/i.test(file.name))
    throw new Error("请选择不超过 192 KiB 的文本、CSV、TSV、JSON 或 Markdown 文件");
  let text;
  try {
    text = new TextDecoder("utf-8", { fatal: true, ignoreBOM: true }).decode(await file.arrayBuffer());
  } catch {
    throw new Error("请选择 UTF-8 编码的文本");
  }
  return { name: file.name, text };
}
async function upload(file) {
  if (!file) return;
  showFile(await readInput(file));
  $("prompt").focus();
}
async function submit(e) {
  e.preventDefault();
  if ($("send").disabled || $("composer-box").hidden) return;
  sending = true;
  refreshSend();
  const original = $("prompt").value;
  const file = attachment;
  const target = $("target").value;
  const current = thread;
  nonce = nonce || crypto.randomUUID();
  try {
    const res = await rpc(file?.artifact ? "reuse" : "submit", {
      text:
        (previewMode && !/^\/plan(?:\s|$)/i.test(original.trim()) ? "/plan " : "") +
        (original.trim() || "分析附件"),
      ...fromFile(file),
      thread: current,
      target,
      nonce,
    });
    if (original === $("prompt").value && current === thread) {
      setPreview(false);
      fill("");
    }
    if (file === attachment && current === thread) showFile(null);
    nonce = null;
    if (current === thread) {
      archived = false;
      if (thread !== res.thread) {
        $("find").value = "";
        selectThread(res.thread);
      } else {
        forceBottom = true;
        sync(true);
      }
    } else {
      sync(true);
    }
  } catch (err) {
    notify(err.message || "提交失败，输入已保留");
  } finally {
    sending = false;
    refreshSend();
  }
}
async function download(id) {
  const file = await rpc("artifact", { id });
  const bytes = new TextEncoder().encode(file.text);
  const digest = Array.from(new Uint8Array(await crypto.subtle.digest("SHA-256", bytes)))
    .map((v) => v.toString(16).padStart(2, "0"))
    .join("");
  if (digest !== file.digest) throw new Error("文件校验失败");
  const url = URL.createObjectURL(new Blob([bytes], { type: "text/markdown;charset=utf-8" }));
  const a = document.createElement("a");
  a.href = url;
  a.download = file.name;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 30000);
}
async function act(btn) {
  const op = btn.dataset.do;
  const key = btn.dataset.id,
    id = Number(key);
  const task = () => allTasks().find((t) => t.id === id);
  if (op.startsWith("watch-")) return watchAction(btn);
  if (op.startsWith("catalog-")) {
    btn.disabled = true;
    try {
      await catalogAction(op.slice(8), id, btn);
    } catch (error) {
      if ($("modal").open && $("validation")) $("validation").textContent = error.message;
      else notify(error.message);
    } finally {
      btn.disabled = false;
    }
    return;
  }
  switch (op) {
    case "edit-note":
      return editNote();
    case "save-note":
      return saveNote();
    case "preview":
      setPreview(!previewMode);
      $("prompt").focus();
      return;
    case "toggle-flow": {
      const open = btn.getAttribute("aria-expanded") !== "true";
      openFlows.set(id, open);
      btn.setAttribute("aria-expanded", String(open));
      btn.nextElementSibling.hidden = !open;
      return;
    }
    case "evidence":
      return showEvidence(id);
    case "pause":
    case "resume":
    case "retry":
      btn.disabled = true;
      try {
        await rpc(op, { id });
        await sync(true);
      } finally {
        btn.disabled = false;
      }
      return;
    case "new":
      setPreview(false);
      $("find").value = "";
      archived = false;
      showFile(null);
      selectThread("new");
      fill("");
      return;
    case "thread":
      $("find").value = "";
      selectThread(key);
      return;
    case "nav":
      closePanels();
      $("shell").classList.add("open-nav");
      return;
    case "inspector":
      if (matchMedia("(max-width:1100px)").matches) {
        closePanels();
        $("shell").classList.add("open-side");
      } else $("shell").classList.toggle("hide-side");
      return;
    case "close":
      closePanels();
      return;
    case "archives":
      archived = !archived;
      $("find").value = "";
      selectThread("");
      return;
    case "rename": {
      originalThread = state.threads.find((t) => t.id === thread);
      if (!originalThread) return;
      modal(
        "修改对话名称",
        '<input id="new-title" maxlength="80" aria-label="对话名称" autocomplete="off"><div id="validation" role="alert"></div>',
        '<span class="space"></span><button class="neutral" data-do="dismiss">取消</button><button class="primary" data-do="save-title">保存</button>',
      );
      const input = $("new-title");
      input.value = originalThread.title;
      input.focus();
      input.select();
      input.onkeydown = (e) => {
        if (e.key === "Enter" && !e.isComposing && e.keyCode !== 229)
          $("modal-actions").querySelector(".primary").click();
      };
      return;
    }
    case "save-title": {
      if (!originalThread) return;
      try {
        await rpc("rename", {
          thread: originalThread.id,
          title: $("new-title").value.trim(),
          expected: originalThread.title,
        });
      } catch (e) {
        $("validation").textContent = e.message;
        return;
      }
      $("modal").close();
      notify("对话名称已同步");
      sync(true);
      return;
    }
    case "archive": {
      const t = state.threads.find((t) => t.id === thread);
      if (!t) return;
      await rpc("archive", { thread, archived: !t.archived });
      notify(t.archived ? "已恢复对话" : "已归档，可从左侧列表恢复");
      archived = false;
      selectThread("");
      return;
    }
    case "starter":
      fill(starters[id][2]);
      return;
    case "attach":
      $("file").click();
      return;
    case "remove-file":
      showFile(null);
      return;
    case "choose":
      $("target").value = key;
      nonce = null;
      drawDevices();
      closePanels();
      $("prompt").focus();
      notify("执行设备已选为 " + label(key));
      return;
    case "jump":
      toBottom();
      return;
    case "earlier":
      return earlier();
    case "copy":
      await navigator.clipboard.writeText(task().output);
      notify("已复制回复");
      return;
    case "pin":
      editMemory({ text: task().output });
      return;
    case "reuse":
      fill(task().text);
      return;
    case "cancel":
      await rpc("cancel", { id });
      sync(true);
      return;
    case "download":
      return download(id);
    case "dismiss":
      $("modal").close();
      return;
    case "add-memory":
      editMemory();
      return;
    case "edit-memory":
      editMemory(state.memories.find((m) => m.id === id));
      return;
    case "save-memory": {
      const text = $("memory-text").value.trim();
      if (!text) {
        $("validation").textContent = "记忆内容不能为空";
        return;
      }
      try {
        await rpc("memory", id ? { id, text, expected: originalMemory } : { text });
      } catch (e) {
        $("validation").textContent = e.message;
        return;
      }
      $("modal").close();
      notify("记忆已同步");
      sync(true);
      return;
    }
    case "remove-memory":
      modal(
        "删除这条记忆？",
        '<p>所有设备会同步删除这条共享记忆。历史对话中的原文会保留。</p><div id="validation" role="alert"></div>',
        '<span class="space"></span><button class="neutral" data-do="dismiss">取消</button><button class="danger" data-do="forget" data-id="' +
          id +
          '">确认删除</button>',
      );
      return;
    case "forget":
      try {
        await rpc("forget", { id, expected: originalMemory });
      } catch (e) {
        $("validation").textContent = e.message;
        return;
      }
      $("modal").close();
      notify("共享记忆已删除");
      sync(true);
      return;
    case "about":
      modal(
        "关于 SuperAgent",
        "<p>从任何一台设备输入需求。选择自动分配后，会根据在线状态、工具、负载和会话记录派工。点击回复上方的设备名称可以看到执行过程。</p>" +
          "<h3>能做什么</h3><p>对话、生成 Markdown 文档、设备检查、固定 CPU 基准测试、联合巡检报告、文本或表格统计、SHA-256 校验。文档保存到执行端的 ~/.superagent/outputs，也可以在对话中下载。没有任意命令执行权限。</p><h3>多步协作</h3><p>试试“Windows 查显卡，Linux 跑分，Mac 保存报告”。先规划模式会等待确认。点开步骤可查看证据。暂停会阻止新的派工。输入 /selftest 可以运行三端工具自测。</p>" +
          "<h3>主动工作</h3><p>只有管理员登记的来源和专用收件目录会被采样。异常模型研判只接收筛选过的状态与数值，原始日志、文件和源码不交给模型。审查不会触发自动部署。</p><h3>数据去向</h3><p>三台受信设备共用云端数据库。先规划会将无附件的任务描述发给模型。对话和文档会将任务、共享记忆和部分历史发给配置的第三方模型。附件仅供云端存储和执行端分析，正文不送给模型。不要输入账号密码或 API 密钥。</p>" +
          "<p>当前模型 · " +
          h(state.model || "等待连接") +
          "</p>",
        '<span class="space"></span><button class="primary" data-do="dismiss">知道了</button>',
      );
      return;
  }
}

document.addEventListener("change", (e) => {
  if (e.target.matches("select[data-sensor]")) changeSource(e.target);
});
document.addEventListener("click", (e) => {
  const btn = e.target.closest("[data-do]");
  if (btn) act(btn).catch((err) => notify(err.message || "操作失败"));
});
$("scrim").onclick = closePanels;
$("file").onchange = async (e) => {
  try {
    await upload(e.target.files[0]);
  } catch (err) {
    notify(err.message);
  } finally {
    e.target.value = "";
  }
};
$("find").oninput = drawThreads;
$("target").onchange = () => {
  nonce = null;
  drawDevices();
};
$("compose").addEventListener("submit", submit);
$("prompt").oninput = () => {
  nonce = null;
  resizeInput();
};
$("prompt").onkeydown = (e) => {
  if (
    e.key === "Enter" &&
    !e.shiftKey &&
    !e.isComposing &&
    e.keyCode !== 229 &&
    !matchMedia("(pointer:coarse)").matches
  ) {
    e.preventDefault();
    $("compose").requestSubmit();
  }
};
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape") closePanels();
  if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k" && !$("modal").open) {
    e.preventDefault();
    document.querySelector('[data-do="new"]').click();
  }
});
$("viewport").onscroll = () => {
  $("jump").hidden = !!radar.page || nearBottom();
};
document.addEventListener("visibilitychange", () => {
  if (!document.hidden) sync(true);
});
window.addEventListener("focus", () => sync(false));
window.addEventListener("hashchange", () => selectThread(location.hash.slice(1), false));
window.addEventListener("online", () => sync(true));
setInterval(() => {
  if (!document.hidden) sync(false);
}, 1800);
drawMessages();
refreshSend();
watchLayout();
sync(true);

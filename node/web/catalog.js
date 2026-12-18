"use strict";

const why = {
  routing: "设备不合适",
  accuracy: "内容有误",
  missing: "遗漏步骤",
  format: "格式不合适",
  slow: "耗时太长",
  other: "其他",
};
const shelf = { files: [], recipes: [], history: false, seq: 0 };
let pendingCatalog = null;

function catalogActions(t) {
  if (!["done", "failed"].includes(t.status)) return "";
  let result = "";
  if (t.status === "done" && t.action === "workflow" && t.input_ref?.kind !== "copy") {
    result += `<button class="text-tool" data-do="catalog-save" data-id="${t.id}" title="保存本次工具和依赖，方便复用">${icon("layer", 14)}保存流程</button>`;
  }
  const current = t.feedback?.rating;
  const flag = (value, title, symbol) =>
    `<button data-do="catalog-${value}" data-id="${t.id}" title="${title}" aria-label="${title}" aria-pressed="${current === value}" class="icon-btn rating">${icon(symbol, 15)}</button>`;
  result += '<span class="space"></span>';
  if (current === "accepted") result += '<small class="good">已采纳</small>';
  if (current === "revise") result += `<small>${h(why[t.feedback.reason] || "需改进")}</small>`;
  if (t.status === "done") result += flag("accepted", "采纳结果", "yes");
  return result + flag("revise", "需要改进", "no");
}
function catalogModal(title, body, footer = "", wide = false) {
  modal(title, body + '<div role="alert" id="validation"></div>', footer);
  $("modal").classList.toggle("wide", wide);
  $("modal").scrollTop = 0;
}
function catalogButton(op, id, text, kind = "neutral") {
  return `<button data-do="catalog-${op}" data-id="${id}" class="${kind}">${text}</button>`;
}
function fromFile(f) {
  if (!f) return {};
  return f.artifact ? { artifact: f.artifact, digest: f.digest } : { file: f };
}
function fileRow(f) {
  const size = f.bytes < 1024 ? f.bytes + " B" : (f.bytes / 1024).toFixed(1) + " KiB";
  return `<div class="file-row">
  <div class="file-head"><span class="file-icon">${icon("doc", 19)}</span><div>
  <button class="doc-source" data-do="catalog-source" data-id="${f.id}" title="打开原对话">${h(f.title)}</button>
  <small>${h(f.name)} · ${size} · ${h(label(f.worker))} · ${datetime(f.updated)}</small>
  </div></div><div class="file-options"><small class="seal" title="SHA-256 · ${h(f.digest)}">${icon("check", 13)} ${h(f.digest.slice(0, 10))}</small>
  ${catalogButton("attach", f.id, "用作附件", "link-btn")}
  ${catalogButton("send", f.id, "另存到设备", "link-btn")}
  ${catalogButton("download", f.id, icon("download", 14) + "下载", "link-btn")}</div></div>`;
}
async function showFiles(more = false) {
  const seq = ++shelf.seq;
  const data = await rpc("files", more ? { before: shelf.files.at(-1).id } : {});
  if (seq !== shelf.seq) return;
  closePanels();
  shelf.files = more ? [...shelf.files, ...data.files] : data.files;
  const body = shelf.files.length
    ? shelf.files.map(fileRow).join("")
    : '<p class="catalog-empty">还没有文件。完成报告或生成 Markdown 后即可在这里找到。</p>';
  catalogModal(
    "成果库",
    `<p>所有设备交付的文件都可以下载、复用或复制到另一台电脑。</p><div class="catalog-list">${body}</div>`,
    data.more ? catalogButton("more", 0, "更多文件") : "",
    true,
  );
  if (more)
    $("modal")
      .querySelectorAll(".file-row")
      [shelf.files.length - data.files.length]?.scrollIntoView({ block: "start" });
}
function recipeRow(r) {
  const dataInfo = r.requires_file ? "需要新附件" : "无需附件";
  return `<div class="file-row"><div class="file-head"><span class="file-icon">${icon("layer", 19)}</span><div>
      <b>${h(r.title)}</b>
      <small>${dataInfo} · ${r.steps.length} 个步骤 · 复用 ${r.runs} 次 · 完成 ${r.successful} 次</small></div></div>
      <div class="recipe-route">${r.steps.map((s, n) => `<span title="${h(label(s.target))}">${n + 1}. ${h(s.label)}</span>`).join("")}</div>
      <div class="file-options">${catalogButton("archive", r.id, r.archived ? "恢复流程" : "归档", "subtle")}<span class="space"></span>
      ${r.archived ? "" : catalogButton("choose", r.id, "使用流程 " + icon("arrow", 13), "link-btn")}</div></div>`;
}
async function showRecipes(history = false) {
  const seq = ++shelf.seq;
  const data = await rpc("recipes", { archived: history });
  if (seq !== shelf.seq) return;
  closePanels();
  shelf.recipes = data.recipes;
  shelf.history = history;
  const body = data.recipes.length
    ? data.recipes.map(recipeRow).join("")
    : `<p class="catalog-empty">${history ? "暂无归档流程" : "还没有常用流程。在已完成的多步任务下点击“保存流程”，下次就能直接复用。"}</p>`;
  catalogModal(
    history ? "已归档流程" : "常用流程",
    `<p>复用工具、设备和执行顺序。不会带入上次的附件或输出。</p><div class="catalog-list">${body}</div>`,
    catalogButton("toggle-recipes", 0, history ? "返回常用流程" : "查看已归档流程", "subtle"),
    true,
  );
}
function reviewStats(s) {
  const card = (k, value) => `<div><b>${h(value)}</b><small>${k}</small></div>`;
  const measured = s.accepted + s.revise;
  const rate = measured ? Math.round((100 * s.accepted) / measured) + "%" : "—";
  return `<p>从开始记录用量时算起，已跟踪 ${s.tracked} 条任务，包含已归档的对话。</p>
  <div class="stat-cards">${card("任务完成", s.done)}${card("无模型调用完成", s.local_done)}${card("已评价任务采纳率", rate)}</div>
  <h3>模型消耗</h3><div class="stat-cards">${card("请求次数", s.requests)}${card("其中规划请求", s.plans)}${card("已知 tokens", s.known_tokens.toLocaleString("zh-CN"))}</div>
  <p>${s.unknown ? "有 " + s.unknown + " 次请求未完整上报用量，未计入 token 总数。" : "上报用量按网关返回值统计。"}等待和本地工具不需要模型调用。</p>
  <h3>交付与反馈</h3>
  <p>已采纳 ${s.accepted} 条，需改进 ${s.revise} 条。${measured ? "只统计主动给出的评价。" : "尚未评价时，不推断结果是否有用。"}</p>
  <div class="recipe-route">${s.reasons.map((r) => `<span>${h(why[r.reason] || "其他")} · ${r.count}</span>`).join("")}</div>
  <p>已复用流程 ${s.replays} 次。失败 ${s.failed} 条，取消 ${s.cancelled} 条。</p>`;
}
function recipeStart(r) {
  pendingCatalog = { recipe: r, nonce: crypto.randomUUID(), file: r.requires_file ? attachment : null };
  const steps = r.steps
    .map(
      (s, n) =>
        `<li><b>${n + 1}. ${h(s.label)}</b> · ${h(label(s.target))}<small>${s.depends.length ? "依赖 " + s.depends.join("、") : "独立执行"}</small></li>`,
    )
    .join("");
  const upload = r.requires_file
    ? `<label class="pick-file">选择本次输入<input id="recipe-file" type="file" accept=".csv,.tsv,.json,.txt,.md,.log"></label><small id="file-status">${pendingCatalog.file ? "已选用输入框中的 " + h(pendingCatalog.file.name) : "需要选择一份新的 UTF-8 文件"}</small>`
    : "";
  catalogModal(
    r.title,
    `<p>将在新对话中按以下步骤执行。</p><ol class="recipe-steps">${steps}</ol>${upload}`,
    catalogButton("recipes", 0, "返回") +
      '<span class="space"></span>' +
      catalogButton("run", r.id, "开始执行", "primary"),
  );
  if (r.requires_file) {
    $("recipe-file").onchange = async (e) => {
      const item = e.target.files[0];
      if (!item) return;
      const current = pendingCatalog;
      current.file = null;
      try {
        const f = await readInput(item);
        if (pendingCatalog !== current || !$("file-status")) return;
        current.file = f;
        current.nonce = crypto.randomUUID();
        $("file-status").textContent = "本次输入 · " + f.name;
        $("validation").textContent = "";
      } catch (e) {
        if ($("validation")) $("validation").textContent = e.message;
      }
    };
  }
}
function copyStart(f) {
  const opts = state.devices
    .filter((d) => d.id !== f.worker)
    .map((d) => `<option value="${h(d.id)}">${h(d.name)}${d.online ? "" : " · 上线后执行"}</option>`)
    .join("");
  pendingCatalog = { file: f, nonce: crypto.randomUUID() };
  catalogModal(
    "另存到设备",
    `<p>将 ${h(f.name)} 的副本保存到所选终端的专用输出目录。原件保留，交付时重新核对 SHA-256。</p>
     <label>接收设备<select id="copy-dest">${opts}</select></label>`,
    catalogButton("files", 0, "返回") +
      '<span class="space"></span>' +
      catalogButton("confirm", f.id, "复制文件", "primary"),
  );
  $("copy-dest").onchange = () => {
    pendingCatalog.nonce = crypto.randomUUID();
  };
}
async function feedback(t, rating, reason = "") {
  const res = await rpc("feedback", { id: t.id, rating, reason, revision: t.feedback?.revision || 0 });
  t.feedback = { revision: res.revision, rating, reason };
  if ($("modal").open) $("modal").close();
  notify(rating === "clear" ? "已撤回评价" : "反馈已同步");
  sync(true);
}
async function catalogAction(op, id, btn) {
  const t = allTasks().find((x) => x.id === id);
  const f = shelf.files.find((x) => x.id === id);
  const r = shelf.recipes.find((x) => x.id === id);
  if (op === "files") return showFiles();
  if (op === "more") return showFiles(true);
  if (op === "recipes") return showRecipes();
  if (op === "toggle-recipes") return showRecipes(!shelf.history);
  if (op === "stats") {
    const stats = await rpc("stats");
    closePanels();
    catalogModal("运行回顾", reviewStats(stats), "", true);
    return;
  }
  if (op === "source") {
    $("modal").close();
    archived = !!f.archived;
    $("find").value = "";
    selectThread(f.thread);
    return;
  }
  if (op === "download") return download(id);
  if (op === "attach") {
    $("modal").close();
    showFile({ artifact: f.id, name: f.name, digest: f.digest });
    $("prompt").focus();
    return;
  }
  if (op === "send") {
    copyStart(f);
    return;
  }
  if (op === "choose") {
    recipeStart(r);
    return;
  }
  if (op === "archive") {
    await rpc("archive_recipe", { id, archived: !r.archived });
    return showRecipes(shelf.history);
  }
  if (op === "confirm" || op === "run") {
    const val = pendingCatalog;
    let payload;
    if (op === "confirm") {
      payload = {
        artifact: f.id,
        digest: f.digest,
        target: $("copy-dest").value,
        nonce: val.nonce,
        thread: "new",
      };
    } else {
      if (r.requires_file && !val.file) throw new Error("先选择本次输入文件");
      payload = { recipe: id, nonce: val.nonce, ...fromFile(val.file) };
    }
    const result = await rpc(op === "confirm" ? "copy" : "replay", payload);
    $("modal").close();
    archived = false;
    if (op === "run" && val.file === attachment) showFile(null);
    $("find").value = "";
    selectThread(result.thread);
    return;
  }
  if (op === "save") {
    catalogModal(
      "保存为常用流程",
      '<p>仅保存工具、设备要求与依赖顺序。旧的文件、提示词和执行结果不会复制。</p><input id="recipe-name" maxlength="42" aria-label="流程名称" placeholder="例如 月度数据核对">',
      '<span class="space"></span>' + catalogButton("save-now", id, "保存流程", "primary"),
    );
    $("recipe-name").value = t.jobs
      .map((j) => j.label)
      .filter((x, i, l) => l.indexOf(x) === i)
      .join(" · ")
      .slice(0, 42);
    $("recipe-name").select();
    return;
  }
  if (op === "save-now") {
    await rpc("save_recipe", { id, title: $("recipe-name").value.trim() });
    $("modal").close();
    notify("已添加到常用流程");
    return;
  }
  if (op === "accepted") return feedback(t, t.feedback?.rating === "accepted" ? "clear" : "accepted");
  if (op === "revise") {
    pendingCatalog = { task: t };
    catalogModal(
      "哪里需要改进？",
      '<p>只在你的工作台记录分类，供后续评估使用。</p><div class="feedback-reasons">' +
        Object.entries(why)
          .map(([k, v]) => catalogButton("reason-" + k, id, v))
          .join("") +
        "</div>",
      t.feedback?.rating === "revise" ? catalogButton("clear", id, "撤回评价", "subtle") : "",
    );
    return;
  }
  if (op.startsWith("reason-")) return feedback(pendingCatalog.task, "revise", op.slice(7));
  if (op === "clear") return feedback(pendingCatalog.task, "clear");
}

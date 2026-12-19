// DOM regression tests. No browser, account, live service or external network is used.
const { test } = require("node:test");
const { strict: assert } = require("node:assert");
const fs = require("node:fs"),
  path = require("node:path"),
  vm = require("node:vm");
const { JSDOM } = require("jsdom");
const { setImmediate: turn } = require("node:timers/promises");
const web = path.join(__dirname, "../../node/web");
const read = (name) => fs.readFileSync(path.join(web, name), "utf8");

const devices = ["mac", "linux", "windows"].map((id, n) => ({
  id,
  name: "PC-" + n,
  online: true,
  load: 10,
  cores: 8,
  ram_mb: 8192,
}));
const makeTask = (status = "review") => ({
  id: 1,
  thread: "main",
  text: "<svg onload='invalid'> 测试输入",
  created: 1000,
  updated: 1003,
  action: "workflow",
  planner: "本地规划",
  source: "mac",
  events: [],
  status,
  output: status === "done" ? "# 交付\n\n<script>unsafe</script>" : "",
  jobs: [
    ["system", "windows", []],
    ["benchmark", "linux", []],
    ["publish", "mac", [1, 2]],
  ].map(([tool, required, depends], i) => ({
    id: i + 1,
    step: i + 1,
    tool,
    required,
    depends,
    worker: status === "done" ? required : "",
    label: ["设备检查", "CPU 基准", "保存报告"][i],
    status: status === "done" ? status : i === 2 ? "blocked" : "waiting",
    attempt: 0,
  })),
  usage: { requests: 0, calls: [], tokens: 0 },
});
function mockState(t) {
  return {
    self: "mac",
    version: "v1",
    model: "fixture",
    thread: "main",
    devices,
    threads: [{ id: "main", title: "测试", updated: 1003 }],
    memories: [],
    tasks: t ? [t] : [],
    active: [],
  };
}
async function instance(ctx, task = makeTask(), responses = {}) {
  const dom = new JSDOM(read("index.html"), {
    url: "http://127.0.0.1:17735/",
    runScripts: "outside-only",
  });
  ctx.after(() => dom.window.close());
  const w = dom.window,
    doc = w.document,
    calls = [];
  w.setInterval = () => 0;
  w.matchMedia = () => ({ matches: false });
  w.TextEncoder = TextEncoder;
  w.TextDecoder = TextDecoder;
  w.AbortSignal = AbortSignal;
  w.HTMLDialogElement.prototype.showModal = function () {
    this.open = true;
  };
  w.HTMLDialogElement.prototype.close = function () {
    this.open = false;
  };
  w.fetch = async (target, options) => {
    assert.equal(target, "/rpc");
    const req = JSON.parse(options.body);
    calls.push(req);
    const handler = responses[req.op];
    const data = handler ? await handler(req.data) : req.op === "state" ? mockState(task) : {};
    return { ok: true, status: 200, json: async () => data };
  };
  for (const tag of doc.querySelectorAll("script[src]")) {
    const file = path.basename(tag.src);
    new vm.Script(read(file), { filename: file }).runInContext(dom.getInternalVMContext());
  }
  await turn();
  const query = (selector) => doc.querySelector(selector);
  const action = async (op) => {
    const button = query('[data-do="' + op + '"]');
    assert.ok(button, op);
    await w.act(button);
    await turn();
  };
  assert.equal(query("#sync").textContent, "已同步");
  return { w, query, calls, action };
}

test("review, parallel branches, progress, and evidence use the real application scripts", async (ctx) => {
  const { query, action, calls } = await instance(ctx, makeTask(), {
    evidence: async () => ({
      step: 1,
      title: "设备检查",
      worker: "windows",
      status: "waiting",
      depends: [],
      result: "<script>alert()</script>",
    }),
  });
  assert.equal(query("#count").textContent, "3 / 3 在线");
  assert.equal(query(".stage-jobs").children.length, 2);
  assert.equal(query(".step-tile.blocked small").textContent, "待确认");
  assert.equal(query(".question svg"), null);
  assert.equal(query(".usage").textContent, "未调用模型");
  assert.equal(calls.filter((c) => c.op === "resume").length, 0);
  await action("evidence");
  assert.equal(query("#modal-body script"), null);
  await action("dismiss");
  await action("resume");
  assert.deepEqual(calls.find((c) => c.op === "resume").data, { id: 1 });
});
test("completed workflows allow reuse and explicit acceptance but never auto-rate a result", async (ctx) => {
  const { query, action, calls } = await instance(ctx, makeTask("done"), {
    feedback: async () => ({ revision: 1 }),
  });
  assert.ok(query(".graph").hidden);
  assert.equal(query(".markdown script"), null);
  assert.equal(calls.filter((r) => r.op === "feedback").length, 0);
  await action("toggle-flow");
  assert.equal(query(".graph").hidden, false);
  await action("catalog-save");
  query("#recipe-name").value = "合成示例";
  await action("catalog-save-now");
  assert.deepEqual(calls.find((c) => c.op === "save_recipe").data, { id: 1, title: "合成示例" });
  await action("catalog-accepted");
  assert.equal(calls.find((c) => c.op === "feedback").data.rating, "accepted");
});
test("artifact reuse submits an ID and digest, not file contents", async (ctx) => {
  const { w, query, action, calls } = await instance(ctx, null, {
    files: async () => ({
      files: [
        {
          id: 7,
          name: "fake.md",
          digest: "a".repeat(64),
          title: "<script>x</script>",
          worker: "linux",
          thread: "main",
          updated: 1000,
          bytes: 24,
        },
      ],
    }),
    reuse: async () => ({ id: 2, thread: "main" }),
  });
  await action("catalog-files");
  assert.equal(query(".file-row script"), null);
  await action("catalog-attach");
  w.fill("分析附件");
  await action("preview");
  await w.submit({ preventDefault() {} });
  const d = calls.find((c) => c.op === "reuse").data;
  assert.equal(d.artifact, 7);
  assert.equal(d.digest, "a".repeat(64));
  assert.equal(d.text, "/plan 分析附件");
  assert.equal(d.file, undefined);
});
test("recipes ask for fresh input and do not send previous task data", async (ctx) => {
  const { query, action, calls } = await instance(ctx, null, {
    recipes: async () => ({
      recipes: [
        {
          id: 4,
          title: "数据检查",
          requires_file: 1,
          steps: [{ target: "auto", label: "哈希", depends: [] }],
        },
      ],
    }),
  });
  await action("catalog-recipes");
  await action("catalog-choose");
  await action("catalog-run");
  assert.match(query("#validation").textContent, /选择/);
  assert.ok(!calls.find((r) => r.op === "replay"));
});
test("incomplete usage and unreviewed tasks do not imply savings or acceptance", async (ctx) => {
  const task = makeTask("done");
  task.usage = {
    requests: 1,
    tokens: null,
    calls: [{ phase: "plan", status: "error", ms: 500, total: null }],
  };
  const { query, action } = await instance(ctx, task, {
    stats: async () => ({
      tracked: 2,
      accepted: 0,
      revise: 0,
      done: 1,
      local_done: 0,
      requests: 1,
      plans: 1,
      known_tokens: 0,
      unknown: 1,
      reasons: [],
      replays: 0,
      failed: 1,
      cancelled: 0,
    }),
  });
  assert.match(query(".usage").textContent, /用量未完整/);
  await action("catalog-stats");
  assert.match(query(".stat-cards").textContent, /—/);
  assert.match(query("#modal-body").textContent, /不推断/);
});

test("context edits use the viewed revision and candidate evidence is escaped", async (ctx) => {
  const task = makeTask("done");
  task.jobs[0].candidates = [
    { worker: "windows", score: 52.3, reason: "matched", history: { count: 3, expired: 0, penalty: 0 } },
    { worker: "linux", score: 24, reason: "<script>fake</script>" },
  ];
  const data = mockState(task);
  data.note = { revision: 2, source: "windows", text: "Only for this thread" };
  const { action, query, calls } = await instance(ctx, task, { state: async () => data });
  assert.match(query("#note-text").textContent, /Only for this/);
  assert.match(query(".scoring").textContent, /52.3/);
  assert.equal(query(".scoring script"), null);
  await action("edit-note");
  query("#note-input").value = "new";
  await action("save-note");
  assert.deepEqual(calls.find((c) => c.op === "note").data, {
    thread: "main",
    text: "new",
    revision: 2,
  });
  assert.ok(!calls.find((c) => c.op === "memory"));
});

function observed() {
  const task = makeTask("attention");
  task.jobs = [];
  task.action = "watch";
  task.source = "observer";
  task.text = "【演练】接口结果不匹配";
  task.output = "# 调查记录\n\n检测到 36，期望 46。<script>unsafe</script>";
  task.observation = {
    kind: "http",
    exercise: 1,
    observed: 1000,
    task: 1,
    state: "attention",
    revision: 3,
    hits: 4,
    resolved: 1020,
    label: "示例接口",
    enabled: 1,
    policy: "model",
    attempts: 1,
  };
  return task;
}
test("automatic reports are visibly pending and require a versioned decision", async (ctx) => {
  const t = observed();
  const s = mockState(t);
  s.attention = { pending: 1 };
  const { query, calls, action } = await instance(ctx, t, { state: async () => s });
  assert.equal(query("#composer-box").hidden, true);
  assert.match(query(".proactive").textContent, /已恢复/);
  assert.match(query(".proactive").textContent, /待审查/);
  assert.ok(!query(".draft-output script"));
  assert.equal(query("#watch-count").textContent, "1");
  assert.ok(!calls.some((c) => c.op === "decide"));
  await action("watch-decide");
  assert.deepEqual(calls.find((c) => c.op === "decide").data, {
    id: 1,
    decision: "accept",
    revision: 3,
  });
  assert.ok(!calls.some((c) => c.op === "submit"));
});
test("review list, source modes and inbox metadata are navigable without new work", async (ctx) => {
  const t = observed();
  const summary = { pending: 1, total: 1, on_count: 1, incidents: 0, checked: 1000 };
  const s = mockState(t);
  s.attention = summary;
  const { w, query, calls, action } = await instance(ctx, t, {
    state: async () => s,
    watch: async () => ({
      summary,
      sources: [
        {
          id: "inbox-mac",
          label: "收件",
          checked: 1000,
          kind: "folder",
          state: "healthy",
          mode: "auto",
          revision: 1,
          policy: "test",
          reading: {},
          detail: "监听中",
        },
      ],
      cases: [{ ...t.observation, thread: "main", id: 1, title: t.text }],
      more: false,
    }),
  });
  await action("watch-nav");
  assert.equal(query("#watch-page").hidden, false);
  assert.match(query(".case-row").textContent, /演练/);
  await w.goWatch("sources");
  assert.ok(query("select[data-sensor]"));
  assert.equal(query('option[value="observe"]'), null);
  await w.goWatch("watch");
  await action("watch-item");
  assert.equal(query("#watch-page").hidden, true);
  assert.equal(query(".question"), null);
  assert.ok(!calls.some((c) => ["submit", "decide", "file_observed"].includes(c.op)));
});

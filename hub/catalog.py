"""Shared, immutable output references and reusable, data-free recipes."""

import json
import time

import plans
import workflows
from routing import LABELS, SECRET
from validation import check, integer, string

MAX_RECIPES = 40


def install(db):
    db.executescript("""
        CREATE TABLE IF NOT EXISTS recipes(
           id INTEGER PRIMARY KEY, title TEXT NOT NULL, source_task INTEGER NOT NULL REFERENCES tasks(id),
           steps TEXT NOT NULL, requires_file INTEGER NOT NULL, creator TEXT NOT NULL,
           created INTEGER NOT NULL, archived INTEGER NOT NULL DEFAULT 0);
        CREATE UNIQUE INDEX IF NOT EXISTS named_active_recipes ON recipes(title) WHERE archived=0;
        CREATE TABLE IF NOT EXISTS task_inputs(
           task INTEGER PRIMARY KEY REFERENCES tasks(id), kind TEXT NOT NULL,
           artifact INTEGER REFERENCES jobs(id), expected TEXT,
           recipe INTEGER REFERENCES recipes(id), review INTEGER NOT NULL DEFAULT 0);
        CREATE INDEX IF NOT EXISTS recipe_invocations ON task_inputs(recipe);
        CREATE TABLE IF NOT EXISTS feedback(
           task INTEGER PRIMARY KEY REFERENCES tasks(id), rating TEXT NOT NULL, reason TEXT NOT NULL,
           device TEXT NOT NULL, updated INTEGER NOT NULL, revision INTEGER NOT NULL);
    """)


def files(store, before=None):
    limit = integer(before) if before is not None else 2**53 - 1
    items = store.rows(
        """SELECT j.id,j.task,j.artifact AS name,j.worker,j.digest,
                length(CAST(j.result AS BLOB)) AS bytes,t.updated,t.thread,h.title,h.archived,
                i.artifact AS source_job FROM jobs j JOIN tasks t ON j.task=t.id
                 JOIN threads h ON h.id=t.thread LEFT JOIN task_inputs i ON i.task=t.id
                 WHERE t.status='done' AND j.status='done' AND j.artifact!='' AND j.id<?
                 ORDER BY j.id DESC LIMIT 51""",
        limit,
    )
    return {"files": items[:50], "more": len(items) > 50}


def get_file(store, ident, expected):
    item = store.one(
        """SELECT j.artifact AS name,j.result AS text,j.digest,j.worker,j.task,t.thread
                         FROM jobs j JOIN tasks t ON j.task=t.id
                         WHERE j.id=? AND j.status='done' AND j.artifact!='' AND t.status='done'""",
        integer(ident),
    )
    check(item, "未找到已交付文件")
    check(
        item["digest"] == expected == workflows.digest(item["text"]),
        "文件摘要不匹配，请刷新列表后重试",
    )
    return item


def save_recipe(store, node, data):
    tid = integer(data.get("id"))
    title = " ".join(string(data.get("title"), 42).split())
    check(not SECRET.search(title), "流程名不能包含凭据")
    task = store.one("SELECT status,action,filename FROM tasks WHERE id=?", tid)
    check(
        task and task["action"] == "workflow" and task["status"] == "done",
        "只能保存已经完成的多步任务",
    )
    check(
        not store.one("SELECT 1 FROM task_inputs WHERE task=? AND kind='copy'", tid),
        "单次文件交接不能保存成流程",
    )
    # Deliberately omit the prompt, previous file, results, UI state and device credentials.
    raw = [
        {k: step[k] for k in ("tool", "target", "depends")}
        for step in workflows.rows(store, tid)
    ]
    required = any(s["tool"] in plans.INPUT_TOOLS for s in raw)
    steps = plans.checked(raw, required)
    check(len(steps) == len(raw), "流程不符合当前版本的工具约束")
    existing = store.one(
        "SELECT id,source_task FROM recipes WHERE archived=0 AND title=?", title
    )
    if existing:
        check(existing["source_task"] == tid, "已有同名流程")
        return {"id": existing["id"]}
    check(
        store.one("SELECT count(*) AS n FROM recipes WHERE archived=0")["n"]
        < MAX_RECIPES,
        "常用流程已满，请先归档不再使用的流程",
    )
    ident = store.db.execute(
        """INSERT INTO recipes(title,source_task,steps,requires_file,creator,created)
                                VALUES(?,?,?,?,?,?)""",
        (title, tid, json.dumps(raw), int(required), node, int(time.time())),
    ).lastrowid
    return {"id": ident}


def recipes(store, archived=False):
    data = store.rows(
        """SELECT r.id,r.title,r.steps,r.requires_file,r.creator,r.created,r.archived,r.source_task,
           count(i.task) AS runs,sum(CASE WHEN t.status='done' THEN 1 ELSE 0 END) AS successful
        FROM recipes r LEFT JOIN task_inputs i ON r.id=i.recipe
            LEFT JOIN tasks t ON i.task=t.id
        WHERE r.archived=? GROUP BY r.id ORDER BY r.id DESC LIMIT 80""",
        int(bool(archived)),
    )
    for r in data:
        r["steps"] = [
            dict(**x, label=plans.TOOLS[x["tool"]]) for x in json.loads(r["steps"])
        ]
    return {"recipes": data}


def archive_recipe(store, data):
    ident = integer(data.get("id"))
    r = store.one("SELECT title FROM recipes WHERE id=?", ident)
    check(r, "未找到流程")
    buried = bool(data.get("archived", True))
    if not buried:
        check(
            not store.one(
                "SELECT 1 FROM recipes WHERE archived=0 AND title=? AND id!=?",
                r["title"],
                ident,
            ),
            "已有同名流程",
        )
        check(
            store.one(
                "SELECT count(*) AS n FROM recipes WHERE archived=0 AND id!=?", ident
            )["n"]
            < MAX_RECIPES,
            "常用流程已满",
        )
    store.db.execute("UPDATE recipes SET archived=? WHERE id=?", (int(buried), ident))
    return {"id": ident, "archived": buried}


def submit(store, node, op, data):
    """Create the task and its frozen input reference inside a single transaction."""
    nonce = string(data.get("nonce"), 90)
    existing = store.one(
        """SELECT id,thread FROM tasks WHERE source=? AND nonce=?""", node, nonce
    )
    if existing:
        return existing
    src = data.get("artifact")
    expected = data.get("digest")
    file = data.get("file")
    thread = data.get("thread", "new")
    if src is not None:
        check(file is None, "一次只能使用一份文件")
        artifact = get_file(store, src, expected)
        file = dict(name=artifact["name"], text=artifact["text"])
    target = data.get("target", "auto")
    recipe = None
    if op == "copy":
        check(
            src is not None and isinstance(target, str) and target in LABELS,
            "请选择目标设备与文件",
        )
        check(target != artifact["worker"], "文件已保存在该设备上")
        text = f"将 {artifact['name']} 的校验副本保存到 {LABELS[target]}"
        if "thread" not in data:
            thread = artifact["thread"]
    elif op == "replay":
        recipe = integer(data.get("recipe"))
        r = store.one(
            "SELECT title,steps,requires_file FROM recipes WHERE id=? AND archived=0",
            recipe,
        )
        check(r, "流程不存在或已归档")
        check(
            bool(r["requires_file"]) == (file is not None),
            "请选择一份新的输入文件" if r["requires_file"] else "这个流程不需要附件",
        )
        check(target == "auto", "复用时使用保存的设备约束")
        text = "复用流程 · " + r["title"]
    else:
        check(op == "reuse" and src is not None, "缺少要继续处理的文件")
        text = string(data.get("text"), 8000)
    ticket = store.submit(
        node, dict(nonce=nonce, text=text, thread=thread, target=target, file=file)
    )
    store.db.execute(
        """INSERT INTO task_inputs(task,kind,artifact,expected,recipe,review)
              VALUES(?,?,?,?,?,?)""",
        (
            ticket["id"],
            op,
            src,
            expected if src else None,
            recipe,
            int(bool(data.get("review"))),
        ),
    )
    if src:
        store.event(
            ticket["id"], "input", node, f"引用已交付文件 · 作业 #{src} · SHA-256 已验"
        )
    return ticket


def restore(store, task):
    inp = store.one("SELECT * FROM task_inputs WHERE task=?", task["id"])
    if not inp or inp["kind"] == "reuse":
        return False
    if inp["kind"] == "copy":
        item = store.one("SELECT filetext FROM tasks WHERE id=?", task["id"])
        if workflows.digest(item["filetext"]) != inp["expected"]:
            raise plans.PlanError("交接文件内容已改变")
        graph = [plans.Step("publish", task["requested"])]
        origin = "文件交接"
    else:
        # Archiving a template only affects future submissions.
        saved = store.one("SELECT steps FROM recipes WHERE id=?", inp["recipe"])
        graph = plans.checked(
            json.loads(saved["steps"]), bool(task["filename"]), task["requested"]
        )
        origin = "复用已验证流程"
    workflows.create(store, task, graph, origin, inp["review"])
    return True


def review(store, node, data):
    tid = integer(data.get("id"))
    task = store.one("SELECT status FROM tasks WHERE id=?", tid)
    check(task and task["status"] in ("done", "failed"), "仅可评价已结束的任务")
    rating = data.get("rating")
    reason = data.get("reason", "")
    check(rating in ("accepted", "revise", "clear"), "评价无效")
    check(rating != "accepted" or task["status"] == "done", "失败任务不能标为采纳")
    check(
        reason in ("", "routing", "accuracy", "format", "missing", "slow", "other")
        and (rating == "revise" or not reason),
        "请选择合适的原因",
    )
    row = store.one("SELECT revision FROM feedback WHERE task=?", tid)
    rev = row["revision"] if row else 0
    check(data.get("revision") == rev, "评价已在其他终端更新，请刷新")
    store.db.execute(
        """INSERT INTO feedback VALUES(?,?,?,?,?,?)
       ON CONFLICT(task) DO UPDATE SET rating=excluded.rating,reason=excluded.reason,
          device=excluded.device,updated=excluded.updated,revision=excluded.revision""",
        (tid, rating, reason, node, int(time.time()), rev + 1),
    )
    return {"id": tid, "revision": rev + 1}


def stats(store):
    summary = store.one("""SELECT count(*) AS tracked,
        coalesce(sum(t.status='done'),0) AS done,
        coalesce(sum(t.status='failed'),0) AS failed,
        coalesce(sum(t.status='cancelled'),0) AS cancelled,
        coalesce(sum(f.rating='accepted'),0) AS accepted,
        coalesce(sum(f.rating='revise'),0) AS revise,
        coalesce(sum(i.kind='replay'),0) AS replays,
        coalesce(sum(t.status='done' AND NOT EXISTS(SELECT 1 FROM model_calls m WHERE m.task=t.id)),0) AS local_done
        FROM tasks t JOIN metered_tasks a ON a.task=t.id LEFT JOIN feedback f ON f.task=t.id
        LEFT JOIN task_inputs i ON i.task=t.id""")
    calls = store.one("""SELECT count(*) AS requests,coalesce(sum(total),0) AS known_tokens,
             count(*)-count(total) AS unknown,coalesce(sum(phase='plan'),0) AS plans FROM model_calls""")
    reasons = store.rows("""SELECT f.reason,count(*) AS count FROM feedback f JOIN metered_tasks m ON m.task=f.task
          WHERE f.rating='revise' GROUP BY f.reason ORDER BY count(*) DESC""")
    return dict(**summary, **calls, reasons=reasons)

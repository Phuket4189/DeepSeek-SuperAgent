package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

const usage = "SuperAgent · 多设备共享助理\n\n" +
	"  superagent open | serve | version\n" +
	"  superagent status [--json]\n" +
	"  superagent watch [--history] [--json]          感知源与待审事项\n" +
	"  superagent review 任务号 accept|dismiss|prepare   采纳、忽略或准备草稿\n" +
	"  superagent sense 来源编号 auto|observe|off      调整已登记来源\n" +
	"  superagent inbox                              查看专用收件目录\n" +
	"  superagent ask [--target auto|remote|gpu|all|windows|linux|mac] [--thread ID|new] [--file PATH] [--json] 内容\n" +
	"  superagent send [同 ask] 内容     提交后立即返回编号\n" +
	"  superagent history [--thread ID] [--json]\n" +
	"  superagent threads | memory | remember 内容 | forget 编号\n" +
	"  superagent task 编号 | pause 编号 | resume 编号 | retry 编号 | cancel 编号\n" +
	"  superagent files | recipes | stats [--json]\n" +
	"  superagent copy --target 设备 作业编号 | ask --artifact 作业编号 内容\n" +
	"  superagent save-recipe 任务编号 名称 | replay [--file PATH] [--review] 流程编号\n" +
	"  superagent note --thread ID [--clear | 约定内容]\n" +
	"  superagent evidence 作业编号     查看执行证据\n" +
	"  superagent download 作业编号        保存到当前目录（不覆盖已有文件）\n\n" +
	"默认续接最近使用的对话。参数需放在正文前。"

func (a *agent) local(op string, d Object, out any) error {
	token, err := os.ReadFile(filepath.Join(a.root, "session"))
	if err != nil {
		return errors.New("请先运行 superagent serve")
	}
	payload, err := json.Marshal(Object{"op": op, "data": d})
	if err != nil {
		return err
	}
	req, err := http.NewRequest("POST", "http://"+a.addr+"/rpc", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-SuperAgent", string(token))
	cl := http.Client{Timeout: 22 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := cl.Do(req)
	if err != nil {
		return errors.New("本地终端服务不可用")
	}
	defer response.Body.Close()
	dec := json.NewDecoder(io.LimitReader(response.Body, maxFrame))
	if response.StatusCode != 200 {
		var problem struct{ Error string }
		if dec.Decode(&problem) != nil {
			return errors.New("本地服务认证失败")
		}
		return errors.New(problem.Error)
	}
	return dec.Decode(out)
}
func showJSON(out any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
func showTask(t Object) {
	fmt.Printf("#%.0f  %s  %s → ", t["id"], t["status"], t["source"])
	workers := []string{}
	merge := ""
	if jobs, ok := t["jobs"].([]any); ok {
		for _, item := range jobs {
			j := item.(map[string]any)
			w := j["worker"].(string)
			if w == "" {
				w = j["required"].(string)
			}
			if j["required"] == "merge" {
				merge = w
				continue
			}
			workers = append(workers, w)
		}
	}
	if len(workers) == 0 {
		workers = append(workers, "hub")
	}
	if merge != "" {
		fmt.Printf("%s → 汇总 %s\n", strings.Join(workers, ", "), merge)
	} else {
		fmt.Println(strings.Join(workers, ", "))
	}
	fmt.Println(t["text"])
	if t["action"] == "workflow" {
		for _, v := range t["jobs"].([]any) {
			j := v.(map[string]any)
			dest := j["worker"]
			if dest == "" {
				dest = j["required"]
			}
			fmt.Printf("  [%v] %v · %v · %v · 作业 #%v", j["step"], j["label"], dest, j["status"], j["id"])
			if deps, ok := j["depends"].([]any); ok && len(deps) > 0 {
				fmt.Printf(" · 依赖 %v", deps)
			}
			if j["artifact"] != "" {
				fmt.Printf(" · 下载编号 %v", j["id"])
			}
			fmt.Println()
		}
	}
	if u, ok := t["usage"].(map[string]any); ok {
		fmt.Printf("模型请求 %v 次", u["requests"])
		if u["tokens"] != nil {
			fmt.Printf(" · %v tokens", u["tokens"])
		} else {
			fmt.Print(" · 用量未完整上报")
		}
		fmt.Println()
	}
	if t["output"] != "" {
		fmt.Println(t["output"])
	}
}
func (a *agent) cli(args []string) error {
	verb := args[0]
	if verb == "inbox" {
		fmt.Println(filepath.Join(a.root, "inbox"))
		return nil
	}
	flags := flag.NewFlagSet(verb, flag.ContinueOnError)
	target := flags.String("target", "auto", "自动或指定设备")
	file := flags.String("file", "", "UTF-8 附件")
	artifact := flags.Int64("artifact", 0, "已交付作业编号")
	review := flags.Bool("review", false, "复用前确认")
	before := flags.Int64("before", 0, "查看更早的文件")
	thread := flags.String("thread", "", "会话 ID 或 new")
	clearNote := flags.Bool("clear", false, "清除此对话约定")
	format := flags.Bool("json", false, "以 JSON 返回结果")
	history := flags.Bool("history", false, "显示已审记录")
	wait := flags.Duration("wait", 3*time.Minute, "最长等待时间")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	body := strings.TrimSpace(strings.Join(flags.Args(), " "))
	query := Object{"thread": *thread}
	var out Object
	switch verb {
	case "watch", "sense":
		query := Object{"history": *history}
		if *before > 0 {
			query["before"] = *before
		}
		if err := a.local("watch", query, &out); err != nil {
			return err
		}
		if *format && verb == "watch" {
			return showJSON(out)
		}
		if verb == "sense" {
			if flags.NArg() != 2 {
				return errors.New("用法：superagent sense 来源编号 auto|observe|off")
			}
			for _, item := range out["sources"].([]any) {
				row := item.(map[string]any)
				if row["id"] == flags.Arg(0) {
					var res Object
					if err := a.local("sense_mode", Object{"source": row["id"], "mode": flags.Arg(1), "revision": row["revision"]}, &res); err != nil {
						return err
					}
					return showJSON(res)
				}
			}
			return errors.New("未找到该感知源")
		}
		meta := out["summary"].(map[string]any)
		fmt.Printf("环境感知 · %v/%v 已启用 · %v 待审或准备中 · %v 持续异常\n", meta["on_count"], meta["total"], meta["pending"], meta["incidents"])
		for _, item := range out["sources"].([]any) {
			row := item.(map[string]any)
			fmt.Printf("  %-23s %-8s %s · %s\n", row["id"], row["mode"], row["label"], row["detail"])
		}
		for _, item := range out["cases"].([]any) {
			row := item.(map[string]any)
			fmt.Printf("#%v  %s · %s\n", row["id"], row["state"], row["title"])
		}
		fmt.Println("自动请求剩余额度", out["available"], "/", out["daily_limit"], "（滚动 24 小时）")
		return nil
	case "review":
		if flags.NArg() != 2 {
			return errors.New("用法：superagent review 任务号 accept|dismiss|prepare")
		}
		id, err := strconv.ParseInt(flags.Arg(0), 10, 64)
		if err != nil || id < 1 {
			return errors.New("请输入有效的任务编号")
		}
		var task struct{ Observation struct{ Revision int64 } }
		if err = a.local("task", Object{"id": id}, &task); err != nil {
			return err
		}
		if task.Observation.Revision == 0 {
			return errors.New("这个任务不是主动审查事项")
		}
		if err = a.local("decide", Object{"id": id, "decision": flags.Arg(1), "revision": task.Observation.Revision}, &out); err != nil {
			return err
		}
		return showJSON(out)
	case "note":
		if *thread == "" || *thread == "new" {
			return errors.New("请通过 --thread 指定已有对话")
		}
		if *clearNote && body != "" {
			return errors.New("清除约定时请勿输入正文")
		}
		var old struct {
			Note struct {
				Text     string
				Revision int64
			}
		}
		if err := a.local("state", query, &old); err != nil {
			return err
		}
		if body == "" && !*clearNote {
			if *format {
				return showJSON(old.Note)
			}
			fmt.Println(old.Note.Text)
			return nil
		}
		if err := a.local("note", Object{"thread": *thread, "revision": old.Note.Revision, "text": body}, &out); err != nil {
			return err
		}
		return showJSON(out)
	case "status", "memory", "history", "threads":
		if verb == "status" || verb == "memory" || verb == "threads" {
			query["thread"] = "new"
		}
		if err := a.local("state", query, &out); err != nil {
			return err
		}
		if *format {
			if verb == "memory" {
				return showJSON(out["memories"])
			}
			if verb == "threads" {
				return showJSON(out["threads"])
			}
			if verb == "status" {
				return showJSON(Object{"self": out["self"], "model": out["model"], "devices": out["devices"]})
			}
			return showJSON(out)
		}
		if verb == "status" {
			fmt.Println("当前设备", out["self"], "·", out["model"])
			for _, item := range out["devices"].([]any) {
				d := item.(map[string]any)
				state := "离线"
				if d["online"] == true {
					state = "在线"
				}
				if d["active"] != nil {
					state = fmt.Sprintf("任务 #%.0f", d["active"])
				}
				fmt.Printf("  %-10s %-20s %s\n", d["id"], d["name"], state)
			}
			return nil
		}
		if verb == "history" {
			fmt.Println("会话", out["thread"])
			for _, item := range out["tasks"].([]any) {
				showTask(item.(map[string]any))
			}
			return nil
		}
		field, title := "memories", "text"
		if verb == "threads" {
			field, title = "threads", "title"
		}
		for _, item := range out[field].([]any) {
			row := item.(map[string]any)
			fmt.Println(row["id"], row[title])
		}
		return nil
	case "files", "recipes", "stats":
		data := Object{}
		if verb == "files" && *before > 0 {
			data["before"] = *before
		}
		if err := a.local(verb, data, &out); err != nil {
			return err
		}
		if *format || verb == "stats" {
			return showJSON(out)
		}
		for _, item := range out[verb].([]any) {
			row := item.(map[string]any)
			if verb == "files" {
				fmt.Printf("#%v  %s · %s · %v B · %s\n", row["id"], row["name"], row["worker"], row["bytes"], row["title"])
			} else {
				req := ""
				if row["requires_file"] == float64(1) {
					req = " · 需要附件"
				}
				fmt.Printf("#%v  %s · %v 步 · %v 次复用%s\n", row["id"], row["title"], len(row["steps"].([]any)), row["runs"], req)
			}
		}
		if out["more"] == true {
			fmt.Println("使用 --before 最后一条编号 查看更多")
		}
		return nil
	case "save-recipe":
		if flags.NArg() < 2 {
			return errors.New("请指定任务编号和流程名")
		}
		id, err := strconv.ParseInt(flags.Arg(0), 10, 64)
		if err != nil || id < 1 {
			return errors.New("请输入有效任务编号")
		}
		if err := a.local("save_recipe", Object{"id": id, "title": strings.Join(flags.Args()[1:], " ")}, &out); err != nil {
			return err
		}
		return showJSON(out)
	case "ask", "send", "copy", "replay":
		if *artifact < 0 {
			return errors.New("请输入有效的作业编号")
		}
		if *artifact > 0 && *file != "" {
			return errors.New("一次只能指定一个输入文件")
		}
		if body == "" && *file == "" && *artifact == 0 {
			return errors.New("缺少任务正文")
		}
		if (*thread == "") && (verb == "replay" || verb == "copy") {
			*thread = "new"
		}
		if *thread == "" {
			var st struct{ Thread string }
			if err := a.local("state", Object{}, &st); err != nil {
				return err
			}
			*thread = st.Thread
		}
		payload := Object{"target": *target, "thread": *thread, "nonce": randomID(), "text": body}
		if *file != "" {
			info, e := os.Stat(*file)
			if e != nil || !info.Mode().IsRegular() || info.Size() > maxAttachment {
				return errors.New("请选择不超过 192 KiB 的常规文件")
			}
			b, err := os.ReadFile(*file)
			if err != nil || len(b) > maxAttachment || !utf8.Valid(b) {
				return errors.New("请选择 UTF-8 文本文件")
			}
			payload["file"] = Object{"name": filepath.Base(*file), "text": string(b)}
			if body == "" {
				payload["text"] = "分析附件"
			}
		}
		op := "submit"
		if verb == "replay" || verb == "copy" {
			id, err := strconv.ParseInt(body, 10, 64)
			if err != nil || id < 1 {
				return errors.New("请输入有效编号")
			}
			op = verb
			delete(payload, "text")
			payload["review"] = *review
			if verb == "copy" {
				if *file != "" || *artifact != 0 {
					return errors.New("复制只需指定来源编号和目标设备")
				}
				*artifact = id
			} else {
				payload["recipe"] = id
			}
		}
		if *artifact > 0 {
			var src struct{ Digest string }
			if err := a.local("artifact", Object{"id": *artifact, "metadata_only": true}, &src); err != nil {
				return err
			}
			payload["artifact"] = *artifact
			payload["digest"] = src.Digest
			if op == "submit" {
				op = "reuse"
				if body == "" {
					payload["text"] = "分析附件"
				}
			}
		}
		if err := a.local(op, payload, &out); err != nil {
			return err
		}
		if verb == "send" {
			return showJSON(out)
		}
		id := out["id"]
		end := time.Now().Add(*wait)
		for {
			var t Object
			if err := a.local("task", Object{"id": id}, &t); err != nil {
				return fmt.Errorf("任务 #%v 已提交，可稍后查看：%w", id, err)
			}
			status := t["status"]
			if status == "review" || status == "paused" {
				if *format {
					return showJSON(t)
				}
				showTask(t)
				fmt.Printf("运行 superagent resume %v 继续，或 superagent cancel %v 取消。\n", id, id)
				return nil
			}
			if status == "done" || status == "failed" || status == "cancelled" || time.Now().After(end) {
				if *format {
					_ = showJSON(t)
				} else {
					showTask(t)
				}
				if status == "done" {
					return nil
				}
				if status == "failed" || status == "cancelled" {
					return errors.New("任务未完成")
				}
				return fmt.Errorf("等待超时，任务 #%v 保留在队列中", id)
			}
			time.Sleep(900 * time.Millisecond)
		}
	case "remember":
		if err := a.local("memory", Object{"text": body}, &out); err != nil {
			return err
		}
		return showJSON(out)
	case "task", "evidence", "forget", "cancel", "download", "pause", "resume", "retry":
		n, err := strconv.ParseInt(body, 10, 64)
		if err != nil || n < 1 {
			return errors.New("请输入有效编号")
		}
		if verb == "download" {
			var artifact struct{ Name, Text, Digest string }
			if err = a.local("artifact", Object{"id": n}, &artifact); err != nil {
				return err
			}
			if artifact.Name != filepath.Base(artifact.Name) || !filepath.IsLocal(artifact.Name) || !strings.HasSuffix(artifact.Name, ".md") || sha(artifact.Text) != artifact.Digest {
				return errors.New("文件校验失败")
			}
			file, err := os.OpenFile(artifact.Name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			_, err = io.WriteString(file, artifact.Text)
			closeErr := file.Close()
			if err != nil {
				return err
			}
			if closeErr != nil {
				return closeErr
			}
			fmt.Println(artifact.Name, artifact.Digest)
			return nil
		}
		if err := a.local(verb, Object{"id": n}, &out); err != nil {
			return err
		}
		if verb == "task" && !*format {
			showTask(out)
			return nil
		}
		return showJSON(out)
	default:
		return errors.New(usage)
	}
}

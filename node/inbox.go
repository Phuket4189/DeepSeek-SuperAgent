package main

import (
	"context"
	"encoding/csv"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"superagent.local/demo/pkg/filetools"
)

// Only a single dedicated, flat directory is eligible. The hub cannot specify a path.
var inboxName = regexp.MustCompile("(?i)^[\\pL\\pN_][\\pL\\pN_ .()（）-]*\\.(csv|tsv|md|txt|json|log)$")
var sensitiveName = regexp.MustCompile("(?i)password|secret|credential|密码|口令|密钥|sk-[a-zA-Z0-9_-]{16,}|gh[pours]_[a-z0-9_]{18,}")
var sensitiveContent = regexp.MustCompile("(?i)-----BEGIN [ A-Z0-9]*PRIVATE KEY-----|sk-[a-zA-Z0-9_-]{16,}|gh[pours]_[a-z0-9_]{18,}|github_pat_[a-z0-9_]{18,}|Bearer\\s+\\S{10,}|(?:password|token|api[_ -]?key|密钥|密码|口令)\\s*[:=：是为,\\t]")
var measureName = regexp.MustCompile("^(数量|金额|销售额|价格|销售量|单价|合计|时长|收入|支出|成本|分数|订单数|amount|total|price|quantity|count|duration|value|qty|score|cost)$")

var requestLine = regexp.MustCompile("(?i)^(?:请)?(?:帮我)?(?:做|做一次|进行|执行|生成|运行|准备|整理|检查|核对|复查|查看|比较|对比)?(三端工具自测|三端自测|终端工具自测|服务器状态复查|服务器运行状态|服务器状态|终端资源对照|三台电脑的资源|三端资源|selftest|serverstatus|capacity)(?:并(?:准备|生成|整理)(?:一份)?报告)?[！!。.]?$")

func inboxIntent(text string) string {
	normalized := strings.ToLower(strings.Join(strings.Fields(text), ""))
	if len(normalized) > 280 {
		return "unrecognized"
	}
	matched := requestLine.FindStringSubmatch(normalized)
	if len(matched) != 2 {
		return "unrecognized"
	}
	switch matched[1] {
	case "三端工具自测", "三端自测", "终端工具自测", "selftest":
		return "selftest"
	case "服务器状态复查", "服务器运行状态", "服务器状态", "serverstatus":
		return "status"
	case "终端资源对照", "三台电脑的资源", "三端资源", "capacity":
		return "capacity"
	}
	return "unrecognized"
}

type stamp struct {
	size, modified int64
	notified       bool
}

func inboxOK(root string) bool {
	for _, dir := range []string{root, filepath.Join(root, "inbox")} {
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			return false
		}
	}
	return true
}

func summarizeFile(name string, bytes []byte) Object {
	raw := string(bytes)
	summary := Object{"name": name, "size": len(bytes), "sha256": sha(raw)}
	if !utf8.Valid(bytes) || strings.ContainsRune(raw, 0) {
		summary["error"] = "invalid_text"
		return summary
	}
	if sensitiveContent.Match(bytes) {
		summary["error"] = "sensitive"
		return summary
	}
	data := strings.TrimPrefix(raw, "\ufeff")
	if strings.HasSuffix(strings.ToLower(name), ".task.txt") {
		summary["intent"] = inboxIntent(data)
		return summary
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".csv", ".tsv":
		r := csv.NewReader(strings.NewReader(data))
		if strings.EqualFold(filepath.Ext(name), ".tsv") {
			r.Comma = '\t'
		}
		header, err := r.Read()
		if err != nil || len(header) > 128 {
			summary["error"] = "invalid_table"
			return summary
		}
		cols := make([]filetools.Column, len(header))
		for i, label := range header {
			label = strings.ToLower(strings.TrimSpace(label))
			if measureName.MatchString(label) {
				cols[i].Name = label
			}
		}
		count := 0
		for {
			row, err := r.Read()
			if err == io.EOF {
				break
			}
			if err != nil {
				summary["error"] = "invalid_table"
				return summary
			}
			count++
			for i, s := range row {
				if cols[i].Name != "" {
					cols[i].Add(s)
				}
			}
		}
		metrics := make([]Object, 0)
		for i, c := range cols {
			if c.Name != "" && c.Count > 0 && c.Count == c.Number && math.Abs(c.Sum) < 1e100 && math.Abs(c.Max) < 1e100 && math.Abs(c.Min) < 1e100 {
				metrics = append(metrics, Object{"index": i + 1, "label": c.Name, "count": c.Count, "sum": c.Sum, "min": c.Min, "max": c.Max})
			}
			if len(metrics) >= 24 {
				break
			}
		}
		summary["metrics"] = metrics
		summary["rows"] = count
		summary["fields"] = len(header)
	default:
		lines := strings.Count(data, "\n")
		if data != "" && !strings.HasSuffix(data, "\n") {
			lines++
		}
		summary["rows"] = lines
		summary["fields"] = utf8.RuneCountInString(data)
	}
	return summary
}

func stableBytes(path string, st os.FileInfo) ([]byte, bool) {
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || !os.SameFile(st, actual) || !singleLink(f, actual) {
		return nil, false
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAttachment+1))
	if err != nil || len(data) > maxAttachment || int64(len(data)) != st.Size() {
		return nil, false
	}
	after, err := os.Lstat(path)
	if err != nil || !os.SameFile(st, after) || st.Size() != after.Size() || !st.ModTime().Equal(after.ModTime()) {
		return nil, false
	}
	return data, true
}

// Require two identical snapshots before processing a file. A failed notification
// is retried; hub-side deduplication handles restarts and lost acknowledgements.
func scanInbox(root string, previous map[string]stamp, notify func(Object) bool) (map[string]stamp, bool) {
	next := map[string]stamp{}
	if !inboxOK(root) {
		return next, false
	}
	dir := filepath.Join(root, "inbox")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return next, false
	}
	sent := 0
	for _, entry := range entries {
		name := entry.Name()
		if !entry.Type().IsRegular() || utf8.RuneCountInString(name) > 120 || !filepath.IsLocal(name) || !inboxName.MatchString(name) || sensitiveName.MatchString(name) {
			continue
		}
		st, err := entry.Info()
		if err != nil || !st.Mode().IsRegular() || st.Size() > maxAttachment {
			continue
		}
		tag := stamp{size: st.Size(), modified: st.ModTime().UnixNano()}
		prior, ok := previous[name]
		if ok && prior.modified == tag.modified && prior.size == tag.size {
			tag.notified = prior.notified
			if !tag.notified && sent < 2 {
				if bytes, ok := stableBytes(filepath.Join(dir, name), st); ok {
					tag.notified = notify(summarizeFile(name, bytes))
					sent++
				}
			}
		}
		next[name] = tag
	}
	return next, true
}

func (a *agent) watchInbox(ctx context.Context) {
	dir := filepath.Join(a.root, "inbox")
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		a.inboxReady.Store(false)
	}
	a.inboxReady.Store(inboxOK(a.root))
	seen := map[string]stamp{}
	ticker := time.NewTicker(6 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if a.inboxUntil.Load() < now.Unix() || a.current() == nil {
				continue
			}
			var ready bool
			seen, ready = scanInbox(a.root, seen, func(data Object) bool {
				if ctx.Err() != nil || time.Now().Unix() > a.inboxUntil.Load() {
					return false
				}
				c, cancel := context.WithTimeout(ctx, 8*time.Second)
				defer cancel()
				return a.call(c, "file_observed", data, nil) == nil
			})
			a.inboxReady.Store(ready)
		}
	}
}

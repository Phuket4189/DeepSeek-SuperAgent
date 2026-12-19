// Package task describes a local, explicitly requested unit of work. Input text
// and model credentials are never part of a task returned by the UI.
package task

import (
	"crypto/rand"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"superagent.local/demo/pkg/filetools"
)

const MaxText = filetools.MaxAttachment
const MaxAnswer = 48 << 10

type Request struct {
	Nonce  string `json:"nonce"`
	Goal   string `json:"goal"`
	Name   string `json:"name"`
	Body   string `json:"body"`
	Mode   string `json:"mode"` // analyze, hash, or compose
	Model  bool   `json:"model"`
	Paused bool   `json:"paused"`
}

type Step struct {
	Tool    string `json:"tool"`
	Status  string `json:"status"`
	Summary string `json:"summary,omitempty"`
}

type Task struct {
	ID           string `json:"id"`
	Revision     int64  `json:"revision"`
	Created      int64  `json:"created"`
	Updated      int64  `json:"updated"`
	State        string `json:"state"`
	Goal         string `json:"goal"`
	Name         string `json:"name,omitempty"`
	Mode         string `json:"mode"`
	Input        string `json:"input_sha256,omitempty"`
	Size         int    `json:"size"`
	Model        bool   `json:"model"`
	Provider     string `json:"provider,omitempty"`
	Steps        []Step `json:"steps"`
	Facts        string `json:"facts,omitempty"`
	Draft        string `json:"draft,omitempty"`
	Digest       string `json:"digest,omitempty"`
	Output       string `json:"output,omitempty"`
	Error        string `json:"error,omitempty"`
	Attempts     int    `json:"model_attempts"`
	Tokens       int    `json:"tokens"`
	UnknownUsage bool   `json:"unknown_usage"`
}

type Event struct {
	Seq      int64  `json:"seq"`
	Task     string `json:"task"`
	Revision int64  `json:"revision"`
	State    string `json:"state"`
	Note     string `json:"note"`
	At       int64  `json:"at"`
}

var (
	allowedName = regexp.MustCompile(`(?i)^[\p{L}\p{N}_][\p{L}\p{N}_ ()（）.-]{0,144}\.(csv|tsv|txt|md|json|log)$`)
	nonce       = regexp.MustCompile(`^[A-Za-z0-9_-]{8,96}$`)
	secret      = regexp.MustCompile(`(?i)(-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----|sk-[a-z0-9_-]{16,}|gh[pousr]_[a-z0-9_]{16,}|github[_]pat_[a-z0-9_]{16,}|bearer\s+\S{8,}|(?:api[_ -]?key|password|secret|token|密码|口令|密钥)["']?\s*[:=：,，\t])`)
	privateName = regexp.MustCompile(`(?i)password|secret|credential|private[_ -]?key|密码|口令|密钥`)
)

func ID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func Now() int64              { return time.Now().UnixMilli() }
func SHA(text string) string  { return filetools.SHA(text) }
func Sensitive(s string) bool { return secret.MatchString(s) }
func ValidFile(name string) bool {
	return allowedName.MatchString(name) && filepath.IsLocal(name) && filepath.Base(name) == name &&
		!privateName.MatchString(name) && !strings.Contains(name, "..") && !Sensitive(name)
}
func (r Request) Fingerprint() string { b, _ := json.Marshal(r); return SHA(string(b)) }
func (r Request) Validate() error {
	if !nonce.MatchString(r.Nonce) {
		return errors.New("无效的请求编号")
	}
	if strings.TrimSpace(r.Goal) == "" || !utf8.ValidString(r.Goal) || utf8.RuneCountInString(r.Goal) > 3000 ||
		strings.ContainsRune(r.Goal, 0) {
		return errors.New("请给出 1 到 3000 个字符的任务目标")
	}
	if !slices.Contains([]string{"analyze", "hash", "compose"}, r.Mode) {
		return errors.New("不支持的任务类型")
	}
	if r.Mode == "compose" {
		if r.Body != "" || r.Name != "" || !r.Model {
			return errors.New("文字起草仅使用目标文字和指定模型")
		}
	} else if !ValidFile(r.Name) || len(r.Body) > MaxText || !utf8.ValidString(r.Body) || strings.ContainsRune(r.Body, 0) {
		return errors.New("仅接受 192 KiB 以内的 UTF-8 文本或表格，不接受路径或二进制文件")
	}
	if Sensitive(r.Goal) || Sensitive(r.Body) {
		return errors.New("检测到疑似凭据，请移除后再提交")
	}
	return nil
}
func New(r Request, provider string) (Task, error) {
	if err := r.Validate(); err != nil {
		return Task{}, err
	}
	t := Task{ID: ID(), Revision: 1, Goal: strings.TrimSpace(r.Goal), Mode: r.Mode, State: "queued",
		Created: Now(), Name: r.Name, Size: len(r.Body), Model: r.Model, Steps: []Step{{Tool: "plan", Status: "pending"}}}
	if r.Name != "" {
		t.Input = SHA(r.Body)
	}
	if r.Model {
		if provider == "" {
			return Task{}, errors.New("未配置模型，可以选择本地统计或文件校验")
		}
		t.Provider = provider
	}
	if r.Paused {
		t.State = "paused"
	}
	t.Updated = t.Created
	return t, nil
}
func (t Task) Next() int {
	for i, s := range t.Steps {
		if s.Status != "done" {
			return i
		}
	}
	return -1
}
func (t Task) NeedsModel(tool string) bool { return t.Model && (tool == "plan" || tool == "compose") }

// A model can propose the order of independent read-only operations, never
// new paths, network destinations or a wider permission set. Publish is not
// a planner operation.
func (t Task) Tools() []string {
	var tools []string
	if t.Name != "" {
		tools = append(tools, "fingerprint")
	}
	if t.Mode == "analyze" {
		tools = append(tools, "statistics")
	}
	return append(tools, "compose", "verify")
}
func (t *Task) Plan(proposed []string) error {
	expected := t.Tools()
	if len(proposed) != len(expected) || len(t.Steps) != 1 || t.Steps[0].Tool != "plan" {
		return errors.New("计划与任务权限不符")
	}
	n := len(expected) - 2
	if !slices.Equal(proposed[n:], expected[n:]) {
		return errors.New("计划必须先生成草稿再独立验证")
	}
	prefix := slices.Clone(proposed[:n])
	slices.Sort(prefix)
	if !slices.Equal(prefix, expected[:n]) {
		return errors.New("计划包含未允许的动作或遗漏了必要检查")
	}
	for _, op := range proposed {
		t.Steps = append(t.Steps, Step{Tool: op, Status: "pending"})
	}
	return nil
}
func (t Task) CheckInput(raw string) error {
	if t.Name == "" {
		if raw != "" || t.Input != "" || t.Mode != "compose" {
			return errors.New("输入不匹配")
		}
	} else if !ValidFile(t.Name) || len(raw) != t.Size || SHA(raw) != t.Input {
		return errors.New("输入快照不完整，已停止任务")
	}
	return nil
}
func (t *Task) Measure(raw string) error {
	if err := t.CheckInput(raw); err != nil {
		return err
	}
	stats, err := filetools.Analyze(t.Name, raw)
	if err != nil {
		return err
	}
	t.Facts = stats
	return nil
}
func (t *Task) Compose(answer string) error {
	if t.Model {
		if strings.TrimSpace(answer) == "" || len(answer) > MaxAnswer || Sensitive(answer) || !utf8.ValidString(answer) {
			return errors.New("模型返回空白、过长或包含疑似凭据的内容")
		}
	} else if answer != "" {
		return errors.New("本地任务不接受模型输出")
	}
	body := "# " + strings.Join(strings.Fields(t.Goal), " ") + "\n\n"
	if answer != "" {
		body += answer + "\n\n"
	}
	if t.Facts != "" {
		body += t.Facts + "\n\n"
	}
	if t.Name != "" {
		body += fmt.Sprintf("## 输入校验\n\n文件 %s · %d 字节\n\nSHA-256 `%s`\n", t.Name, t.Size, t.Input)
	}
	t.Draft = body
	t.Digest = SHA(body)
	return nil
}

// Verify reopens the captured input through the store. It independently checks
// the tabular shape, embedded evidence and artifact bytes, not model semantics.
func (t Task) Verify(raw string) error {
	if err := t.CheckInput(raw); err != nil {
		return err
	}
	if t.Draft == "" || t.Digest != SHA(t.Draft) || Sensitive(t.Draft) {
		return errors.New("草稿完整性校验失败")
	}
	if t.Name != "" && !strings.HasSuffix(t.Draft, "SHA-256 `"+t.Input+"`\n") {
		return errors.New("草稿缺少输入摘要")
	}
	if t.Mode == "analyze" {
		if t.Facts == "" || !strings.Contains(t.Draft, t.Facts) {
			return errors.New("缺少工具证据")
		}
		body := strings.TrimPrefix(raw, "\ufeff")
		ext := strings.ToLower(filepath.Ext(t.Name))
		if ext == ".csv" || ext == ".tsv" {
			r := csv.NewReader(strings.NewReader(body))
			if ext == ".tsv" {
				r.Comma = '\t'
			}
			header, err := r.Read()
			if err != nil {
				return errors.New("读取表头失败")
			}
			rows := 0
			for {
				values, err := r.Read()
				if err == io.EOF {
					break
				}
				if err != nil || len(values) != len(header) {
					return errors.New("列数校验失败")
				}
				rows++
			}
			if !strings.HasPrefix(t.Facts, fmt.Sprintf("**%s** · %d 行数据，%d 列\n", t.Name, rows, len(header))) {
				return errors.New("复算行列数不一致")
			}
		} else if !strings.Contains(t.Facts, t.Input) {
			return errors.New("文本统计缺少摘要")
		}
	}
	return nil
}

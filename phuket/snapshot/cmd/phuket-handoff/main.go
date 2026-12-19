// phuket-handoff is a synthetic M3 exercise. It does not open a real project,
// enroll a device, run downloaded code or extend M2 permissions.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/csv"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	snap "github.com/Phuket4189/DeepSeek-SuperAgent/phuket/snapshot"
)

const (
	orders = "item,qty,amount\nBook,3,22\nPen,5,14\nClip,1,10\n"
	notes  = "This file belongs to a different component.\n"
	report = "app/report.md"
	proof  = "app/check.json"
	title  = "# 订单核对 · 分派时的草稿"
	latest = "# 订单核对 · 本人随后编辑的标题"
	marker = "phuket.synthetic-handoff.v1"
)

var (
	bad      = errors.New("此命令仅接受专用的合成演练材料")
	required = []string{report, "docs/readme.md", "orders.csv"}
)

type metadata struct {
	Format   string `json:"format"`
	Scope    string `json:"scope"`
	Start    string `json:"start"`
	Task     string `json:"task"`
	Scenario string `json:"scenario"`
	Index    string `json:"index_digest"`
}
type output struct {
	System          string          `json:"system"`
	Step            string          `json:"step"`
	Scenario        string          `json:"scenario,omitempty"`
	Scope           string          `json:"scope,omitempty"`
	Manifest        string          `json:"manifest,omitempty"`
	Blocks          int             `json:"payload_blocks,omitempty"`
	Bytes           int64           `json:"payload_bytes,omitempty"`
	ReviewID        string          `json:"review,omitempty"`
	State           string          `json:"state,omitempty"`
	Conflicts       []snap.Conflict `json:"conflicts,omitempty"`
	Checks          []snap.Result   `json:"checks,omitempty"`
	Receipt         *snap.Receipt   `json:"receipt,omitempty"`
	IndexIntact     bool            `json:"index_intact,omitempty"`
	KeptUserEdit    bool            `json:"kept_user_edit,omitempty"`
	HasCorrectTotal bool            `json:"correct_total,omitempty"`
}
type facts struct {
	Rows     int `json:"rows"`
	Quantity int `json:"quantity"`
	Amount   int `json:"amount"`
}

func draft(heading string, total int) string {
	return fmt.Sprintf("%s\n\n## 本次工作\n\n复核已保存的合成订单。\n\n## 合计金额\n\n%d\n", heading, total)
}
func sha(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func encode(v any) []byte { b, _ := json.Marshal(v); return b }
func emit(v output) error { v.System = runtime.GOOS; return json.NewEncoder(os.Stdout).Encode(v) }
func create(dir string) error {
	if !filepath.IsAbs(dir) {
		return bad
	}
	return os.Mkdir(dir, 0700)
}
func writeNew(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}
func read(path string) ([]byte, error) {
	f, err := os.Lstat(path)
	if err != nil || !f.Mode().IsRegular() || f.Size() > 2<<20 {
		return nil, bad
	}
	return os.ReadFile(path)
}
func readAt(dir, name string) (string, error) {
	b, e := read(filepath.Join(dir, name))
	return string(b), e
}
func index(dir string) (string, error) {
	b, err := read(filepath.Join(dir, ".git", "index"))
	if err != nil {
		return "", err
	}
	return sha(b), nil
}
func git(ctx context.Context, dir string, args ...string) error {
	prefix := []string{"--no-pager", "-c", "core.hooksPath=" + os.DevNull, "-c", "core.fsmonitor=false",
		"-c", "protocol.allow=never", "-c", "user.name=Demo", "-c", "user.email=demo@example.invalid"}
	c := exec.CommandContext(ctx, "git", append(prefix, args...)...)
	c.Dir = dir
	for _, name := range []string{"PATH", "SystemRoot", "WINDIR", "TMPDIR", "TEMP", "TMP"} {
		if v := os.Getenv(name); v != "" {
			c.Env = append(c.Env, name+"="+v)
		}
	}
	c.Env = append(c.Env, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_TERMINAL_PROMPT=0")
	return c.Run()
}
func pack(ctx context.Context, s *snap.Store, id string, delta []string, path string) (snap.Progress, error) {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return snap.Progress{}, err
	}
	sent, err := s.Send(ctx, id, delta, f)
	if err == nil {
		err = f.Sync()
	}
	return sent, errors.Join(err, f.Close())
}
func receive(ctx context.Context, s *snap.Store, expected, path string) error {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 2<<20 {
		return bad
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	p, err := s.Receive(ctx, expected, io.LimitReader(f, 2<<20+1))
	if err != nil {
		return err
	}
	if !p.Complete {
		return snap.ErrIncomplete
	}
	return nil
}

func prepare(ctx context.Context, dir, scenario string) error {
	if !slices.Contains([]string{"requested", "discovered", "conflict"}, scenario) {
		return bad
	}
	if err := create(dir); err != nil {
		return err
	}
	project := filepath.Join(dir, "project")
	for _, p := range []string{"app", "docs"} {
		if err := os.MkdirAll(filepath.Join(project, p), 0700); err != nil {
			return err
		}
	}
	for p, v := range map[string]string{report: draft("# 初版", 36), "docs/readme.md": notes, "removed.txt": "old\n"} {
		if err := writeNew(filepath.Join(project, p), []byte(v)); err != nil {
			return err
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"add", "--all"}, {"commit", "-qm", "synthetic"}} {
		if err := git(ctx, project, args...); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(project, report), []byte(draft("# 暂存版", 36)), 0600); err != nil {
		return err
	}
	if err := git(ctx, project, "add", report); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(project, report), []byte(draft(title, 36)), 0600); err != nil {
		return err
	}
	if err := writeNew(filepath.Join(project, "orders.csv"), []byte(orders)); err != nil {
		return err
	}
	if err := os.Remove(filepath.Join(project, "removed.txt")); err != nil {
		return err
	}
	if err := writeNew(filepath.Join(project, ".env"), []byte("synthetic excluded fixture\n")); err != nil {
		return err
	}
	m := metadata{Format: marker, Scope: snap.NewScope(), Task: snap.NewScope(), Scenario: scenario}
	var err error
	if m.Index, err = index(project); err != nil {
		return err
	}
	s, err := snap.Open(filepath.Join(dir, "store"), m.Scope)
	if err != nil {
		return err
	}
	defer s.Close()
	captured, err := s.CaptureTree(ctx, project, snap.Options{Required: required})
	if err != nil {
		return err
	}
	if err = checkStart(captured.Manifest); err != nil {
		return err
	}
	m.Start = captured.Manifest.ID()
	sent, err := pack(ctx, s, m.Start, nil, filepath.Join(dir, "outgoing.pkt"))
	if err != nil {
		return err
	}
	// Simulate a user continuing to edit after dispatch. The worker can only
	// receive the earlier version, never this new title.
	amount := 36
	if scenario == "conflict" {
		amount = 57
	}
	if err = os.WriteFile(filepath.Join(project, report), []byte(draft(latest, amount)), 0600); err != nil {
		return err
	}
	if err = writeNew(filepath.Join(dir, "fixture.json"), encode(m)); err != nil {
		return err
	}
	return emit(output{Step: "prepared", Scenario: scenario, Scope: m.Scope, Manifest: m.Start, Blocks: sent.Sent, Bytes: sent.Bytes})
}
func checkStart(m snap.Manifest) error {
	expected := map[string]string{report: draft(title, 36), "orders.csv": orders, "docs/readme.md": notes}
	if len(m.Files) != 3 || !slices.Equal(m.Deleted, []string{"removed.txt"}) || m.Base == "" {
		return bad
	}
	for _, f := range m.Files {
		want, ok := expected[f.Path]
		if !ok || f.Digest != sha([]byte(want)) || f.Exec || f.Binary {
			return bad
		}
	}
	if !slices.ContainsFunc(m.Changes, func(c snap.Change) bool { return c.Path == report && c.Index == "modified" && c.Work == "modified" }) {
		return bad
	}
	if !slices.ContainsFunc(m.Changes, func(c snap.Change) bool { return c.Path == "orders.csv" && c.Work == "untracked" }) {
		return bad
	}
	return nil
}
func work(ctx context.Context, dir, input, scope, start string) error {
	if err := create(dir); err != nil {
		return err
	}
	s, err := snap.Open(filepath.Join(dir, "store"), scope)
	if err != nil {
		return err
	}
	defer s.Close()
	if err = receive(ctx, s, start, input); err != nil {
		return err
	}
	m, err := s.Verified(ctx, start)
	if err != nil {
		return err
	}
	if err = checkStart(m); err != nil {
		return err
	}
	w, err := s.Materialize(ctx, start, filepath.Join(dir, "workspace"))
	if err != nil {
		return err
	}
	raw, err := readAt(w, "orders.csv")
	if err != nil || raw != orders {
		return bad
	}
	rows, err := csv.NewReader(strings.NewReader(raw)).ReadAll()
	if err != nil {
		return err
	}
	stat := facts{Rows: len(rows) - 1}
	for _, row := range rows[1:] {
		count, e1 := strconv.Atoi(row[1])
		amount, e2 := strconv.Atoi(row[2])
		if e1 != nil || e2 != nil {
			return bad
		}
		stat.Quantity += count
		stat.Amount += amount
	}
	if err = os.WriteFile(filepath.Join(w, report), []byte(draft(title, stat.Amount)), 0600); err != nil {
		return err
	}
	if err = writeNew(filepath.Join(w, proof), encode(stat)); err != nil {
		return err
	}
	result, err := s.CaptureAgainst(ctx, start, w, snap.Options{Required: required})
	if err != nil {
		return err
	}
	id := result.Manifest.ID()
	delta, err := s.Delta(id, start)
	if err != nil {
		return err
	}
	p, err := pack(ctx, s, id, delta, filepath.Join(dir, "result.pkt"))
	if err != nil {
		return err
	}
	return emit(output{Step: "computed", Scope: scope, Manifest: id, Blocks: p.Sent, Bytes: p.Bytes, HasCorrectTotal: stat.Amount == 46})
}

func checkSuite() snap.Suite {
	return snap.Suite{Version: "synthetic-orders/v1",
		Units: map[string][]string{report: {"orders.csv"}, proof: {"orders.csv"}, "orders.csv": nil, "docs/readme.md": nil},
		Checks: []snap.Check{
			{Name: "combined-report", Covers: []string{report}, Run: func(ctx context.Context, r snap.Reader) error {
				raw, err := r.Read(report)
				if err != nil || string(raw) != draft(latest, 22+14+10) {
					return bad
				}
				return nil
			}},
			{Name: "reconcile-source", Covers: []string{proof}, Run: func(ctx context.Context, r snap.Reader) error {
				data, err := r.Read("orders.csv")
				if err != nil || string(data) != orders {
					return bad
				}
				fields, err := r.Read(proof)
				if err != nil {
					return err
				}
				if string(fields) != string(encode(facts{3, 3 + 5 + 1, 22 + 14 + 10})) {
					return bad
				}
				return nil
			}},
			{Name: "unaffected-docs", Covers: []string{"docs/readme.md"}, Run: func(ctx context.Context, r snap.Reader) error {
				raw, err := r.Read("docs/readme.md")
				if err != nil || string(raw) != notes {
					return bad
				}
				return nil
			}},
		}}
}
func loadTarget(ctx context.Context, dir string) (metadata, *snap.Store, *snap.Target, error) {
	var m metadata
	invalid := func() (metadata, *snap.Store, *snap.Target, error) { return metadata{}, nil, nil, bad }
	for _, name := range []string{".", "project", "store", "project/.git", "project/app"} {
		st, e := os.Lstat(filepath.Join(dir, name))
		if e != nil || !st.IsDir() {
			return invalid()
		}
	}
	raw, err := read(filepath.Join(dir, "fixture.json"))
	if err != nil || json.Unmarshal(raw, &m) != nil || m.Format != marker || !slices.Contains([]string{"requested", "discovered", "conflict"}, m.Scenario) {
		return invalid()
	}
	project := filepath.Join(dir, "project")
	idx, err := index(project)
	if err != nil || idx != m.Index {
		return invalid()
	}
	if data, err := readAt(project, "orders.csv"); err != nil || data != orders {
		return invalid()
	}
	s, err := snap.Open(filepath.Join(dir, "store"), m.Scope)
	if err != nil {
		return invalid()
	}
	initial, err := s.Verified(ctx, m.Start)
	if err != nil || checkStart(initial) != nil {
		s.Close()
		return invalid()
	}
	from := "requested"
	if m.Scenario == "discovered" {
		from = "discovered"
	}
	d := snap.Delivery{ID: m.Task, Origin: from, Auto: true, Start: m.Start, Writable: []string{report, proof}, Options: snap.Options{Required: required}}
	target, err := s.Bind(project, d, checkSuite())
	if err != nil {
		s.Close()
		return invalid()
	}
	return m, s, target, nil
}
func inspect(ctx context.Context, dir, packet, returned string) error {
	m, s, t, err := loadTarget(ctx, dir)
	if err != nil {
		return err
	}
	defer s.Close()
	if err = receive(ctx, s, returned, packet); err != nil {
		return err
	}
	q, err := t.Prepare(ctx, returned)
	if err != nil {
		return err
	}
	if err = writeNew(filepath.Join(dir, "review.json"), encode(q)); err != nil {
		return err
	}
	if q.Plan.Candidate != "" {
		v, err := s.Verified(ctx, q.Plan.Candidate)
		if err != nil {
			return err
		}
		f, ok := v.File(report)
		if !ok || f.Digest != sha([]byte(draft(latest, 46))) || !q.Evidence.Passed() {
			return bad
		}
		if err = writeNew(filepath.Join(dir, "preview.md"), []byte(draft(latest, 46))); err != nil {
			return err
		}
	}
	return emit(output{Step: "prepared-review", Scenario: m.Scenario, State: q.State, ReviewID: q.ID(), Checks: q.Evidence.Results, Conflicts: q.Plan.Conflicts})
}
func decide(ctx context.Context, dir, expected, action string) error {
	m, s, t, err := loadTarget(ctx, dir)
	if err != nil {
		return err
	}
	defer s.Close()
	data, err := read(filepath.Join(dir, "review.json"))
	var review snap.Review
	if err != nil || json.Unmarshal(data, &review) != nil || review.ID() != expected {
		return bad
	}
	receipt, err := t.Decide(ctx, review, expected, action)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "project")
	idx, err := index(path)
	if err != nil {
		return err
	}
	body, err := readAt(path, report)
	if err != nil {
		return err
	}
	ok := body == draft(latest, 46)
	if idx != m.Index || receipt.State == "applied" && !ok {
		return bad
	}
	return emit(output{Step: "decision", Scenario: m.Scenario, State: receipt.State, Receipt: &receipt,
		ReviewID: expected, KeptUserEdit: strings.HasPrefix(body, latest+"\n"), HasCorrectTotal: ok, IndexIntact: idx == m.Index})
}

const usage = `Phuket Agent · M3 仅合成工程
  phuket-handoff prepare NEW_DIR requested|discovered|conflict
  phuket-handoff work NEW_DIR OUTGOING_PACKET SCOPE START_ID
  phuket-handoff inspect SOURCE_DIR RESULT_PACKET RETURNED_ID
  phuket-handoff decide SOURCE_DIR REVIEW_ID automatic|approve|reject

prepare 和 work 要求使用不存在的新目录。命令只处理内置的演练项目。
不会读取其他业务项目或更改设备授权。`

func run(args []string) error {
	if len(args) == 0 || args[0] == "help" || args[0] == "--help" {
		fmt.Println(usage)
		return nil
	}
	if len(args) < 3 {
		return bad
	}
	dir, err := filepath.Abs(args[1])
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Second)
	defer cancel()
	switch {
	case args[0] == "prepare" && len(args) == 3:
		return prepare(ctx, dir, args[2])
	case args[0] == "work" && len(args) == 5:
		return work(ctx, dir, args[2], args[3], args[4])
	case args[0] == "inspect" && len(args) == 4:
		return inspect(ctx, dir, args[2], args[3])
	case args[0] == "decide" && len(args) == 4:
		return decide(ctx, dir, args[2], args[3])
	}
	return bad
}
func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

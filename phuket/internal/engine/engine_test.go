package engine

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/local"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
)

type fake struct {
	plans    int
	answers  int
	invalid  bool
	entered  chan struct{}
	release  chan struct{}
	received string
}

func (f *fake) Identity() string { return "fixture-v1" }
func (f *fake) Plan(ctx context.Context, goal string, tools []string) ([]string, int, error) {
	f.plans++
	if f.entered != nil {
		close(f.entered)
		select {
		case <-f.release:
		case <-ctx.Done():
			return nil, -1, ctx.Err()
		}
	}
	if f.invalid {
		return []string{"publish"}, 9, nil
	}
	return tools, 9, nil
}
func (f *fake) Compose(_ context.Context, goal, facts string) (string, int, error) {
	f.answers++
	f.received = goal + "\n" + facts
	return "合计 46。", 11, nil
}
func open(t *testing.T, home string, m Model) *Engine {
	t.Helper()
	s, err := local.Open(home)
	if err != nil {
		t.Fatal(err)
	}
	e, err := New(s, m)
	if err != nil {
		t.Fatal(err)
	}
	return e
}
func request() task.Request {
	return task.Request{Goal: "统计并核对", Mode: "analyze", Nonce: "fixture-123",
		Name: "sales.csv", Body: "item,amount\nlocal-only-note,22\nb,14\nc,10\n"}
}
func fetch(t *testing.T, e *Engine, id string) task.Task {
	t.Helper()
	x, err := e.store.Get(id)
	if err != nil {
		t.Fatal(err)
	}
	return x
}
func control(t *testing.T, e *Engine, v task.Task, action string) task.Task {
	t.Helper()
	q, err := e.Control(Control{ID: v.ID, Revision: v.Revision, Digest: v.Digest, Action: action})
	if err != nil {
		t.Fatal(action, err)
	}
	return q
}
func runAll(t *testing.T, e *Engine) {
	t.Helper()
	for i := 0; i < 18; i++ {
		err := e.Step(t.Context())
		if errors.Is(err, local.ErrMissing) {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	t.Fatal("step loop did not settle")
}
func TestPauseRestartOnePublication(t *testing.T) {
	home := filepath.Join(t.TempDir(), "store")
	e := open(t, home, nil)
	v, err := e.Submit(request())
	if err != nil {
		t.Fatal(err)
	}
	if err = e.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	paused := control(t, e, fetch(t, e, v.ID), "pause")
	if paused.Next() != 1 {
		t.Fatalf("%+v", paused)
	}
	if err = e.store.Close(); err != nil {
		t.Fatal(err)
	}
	e = open(t, home, nil)
	runAll(t, e)
	if fetch(t, e, v.ID).State != "paused" {
		t.Fatal("pause lost")
	}
	control(t, e, paused, "resume")
	runAll(t, e)
	review := fetch(t, e, v.ID)
	if review.State != "review" || review.Draft == "" || review.Attempts != 0 {
		t.Fatalf("%+v", review)
	}
	if _, err = e.Control(Control{review.ID, review.Revision, "approve", "stale"}); !errors.Is(err, local.ErrConflict) {
		t.Fatal("accepted stale approval")
	}
	entries, err := os.ReadDir(filepath.Join(home, "outputs"))
	if err != nil || len(entries) != 0 {
		t.Fatal("early publication")
	}
	writing := control(t, e, review, "approve")
	// Stop after the exclusive file link, before the task status acknowledgement.
	if _, err = e.store.Publish(writing); err != nil {
		t.Fatal(err)
	}
	if err = e.store.Close(); err != nil {
		t.Fatal(err)
	}
	e = open(t, home, nil)
	defer e.store.Close()
	runAll(t, e)
	done := fetch(t, e, v.ID)
	if done.State != "done" || done.Digest != review.Digest {
		t.Fatal("unconfirmed file")
	}
	entries, err = os.ReadDir(filepath.Join(home, "outputs"))
	if err != nil || len(entries) != 1 {
		t.Fatal("repeated file")
	}
	history, err := e.store.Events(v.ID, 0)
	if err != nil || int64(len(history)) != done.Revision {
		t.Fatal("lost events")
	}
	starts := 0
	for _, ev := range history {
		if ev.Note == "开始任务规划" {
			starts++
		}
	}
	if starts != 1 {
		t.Fatal("completed step repeated")
	}
}

func TestAgentPlanLimitedAndInputFiltered(t *testing.T) {
	for _, bad := range []bool{false, true} {
		f := &fake{invalid: bad}
		e := open(t, filepath.Join(t.TempDir(), "store"), f)
		r := request()
		r.Model = true
		v, err := e.Submit(r)
		if err != nil {
			t.Fatal(err)
		}
		runAll(t, e)
		v = fetch(t, e, v.ID)
		if bad {
			if v.State != "failed" || f.answers != 0 || v.Output != "" {
				t.Fatal("bad plan executed")
			}
		} else {
			if v.State != "review" || v.Tokens != 20 || v.Attempts != 2 || f.plans != 1 || f.answers != 1 {
				t.Fatalf("%+v", v)
			}
			if strings.Contains(f.received, "local-only-note") || !strings.Contains(f.received, "46") {
				t.Fatal("model payload")
			}
			if control(t, e, v, "reject").State != "rejected" {
				t.Fatal("wrong review state")
			}
		}
		e.store.Close()
	}
}

func TestRevokeDuringModelRequest(t *testing.T) {
	f := &fake{entered: make(chan struct{}), release: make(chan struct{})}
	e := open(t, filepath.Join(t.TempDir(), "store"), f)
	defer e.store.Close()
	r := request()
	r.Model = true
	v, err := e.Submit(r)
	if err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- e.Step(t.Context()) }()
	select {
	case <-f.entered:
	case <-time.After(2 * time.Second):
		t.Fatal("not running")
	}
	control(t, e, fetch(t, e, v.ID), "revoke")
	select {
	case err := <-waited:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("not cancelled")
	}
	runAll(t, e)
	v = fetch(t, e, v.ID)
	if v.State != "revoked" || v.Draft != "" || !v.UnknownUsage {
		t.Fatal("revocation lost")
	}
	if _, err = e.store.Body(v.ID); err == nil {
		t.Fatal("snapshot retained")
	}
}
func TestInterruptedModelRequiresExplicitRetry(t *testing.T) {
	home := filepath.Join(t.TempDir(), "store")
	f := &fake{}
	e := open(t, home, f)
	r := request()
	r.Model = true
	v, err := e.Submit(r)
	if err != nil {
		t.Fatal(err)
	}
	v.State = "active"
	v.Steps[0].Status = "active"
	v.Attempts++
	if _, err = e.store.Change(v, "simulated interruption"); err != nil {
		t.Fatal(err)
	}
	e.store.Close()
	e = open(t, home, f)
	defer e.store.Close()
	runAll(t, e)
	v = fetch(t, e, v.ID)
	if v.State != "uncertain" || f.plans != 0 {
		t.Fatal("blind retry")
	}
	control(t, e, v, "confirm_retry")
	runAll(t, e)
	v = fetch(t, e, v.ID)
	if v.State != "review" || v.Attempts != 3 || !v.UnknownUsage {
		t.Fatal("invalid retry state")
	}
}
func TestLostModelLeavesLocalWorkAvailable(t *testing.T) {
	home := filepath.Join(t.TempDir(), "store")
	e := open(t, home, &fake{})
	r := request()
	r.Model = true
	v, err := e.Submit(r)
	if err != nil {
		t.Fatal(err)
	}
	e.store.Close()
	e = open(t, home, nil)
	defer e.store.Close()
	second := request()
	second.Nonce = "local-only-2"
	other, err := e.Submit(second)
	if err != nil {
		t.Fatal(err)
	}
	runAll(t, e)
	if fetch(t, e, v.ID).State != "blocked" || fetch(t, e, other.ID).State != "review" {
		t.Fatal("blocked queue")
	}
}

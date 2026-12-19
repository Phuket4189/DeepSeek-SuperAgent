package snapshot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type scenario struct {
	store  *Store
	target *Target
	dir    string
	remote string
	review Review
}

func change(t *testing.T, origin string, auto bool, withGit bool) *scenario {
	t.Helper()
	s := storage(t, NewScope())
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "base\n2\n3\n4\n")
	writeFile(t, dir, "b.txt", "before")
	writeFile(t, dir, "other.txt", "user notes")
	if withGit {
		commitFixture(t, dir)
		writeFile(t, dir, "a.txt", "staged\n2\n3\n4\n")
		runGit(t, dir, "add", "a.txt")
	}
	writeFile(t, dir, "a.txt", "saved\n2\n3\n4\n")
	start := manifest(t, s, dir, Options{})
	w := working(t, s, start)
	writeFile(t, w, "a.txt", "saved\n2\n3\nfour\n")
	writeFile(t, w, "b.txt", "after")
	remote := after(t, s, start, w, Options{})
	writeFile(t, dir, "a.txt", "my edit\n2\n3\n4\n")
	d := Delivery{ID: NewScope(), Origin: origin, Auto: auto, Start: start, Writable: []string{"a.txt", "b.txt"}}
	suite := Suite{Version: "v1", Checks: []Check{{"independent", nil, func(ctx context.Context, r Reader) error {
		b, err := r.Read("a.txt")
		if err != nil || string(b) != "my edit\n2\n3\nfour\n" {
			return ErrUnverified
		}
		if m, ok := r.Info("b.txt"); !ok || m.Digest != hash([]byte("after")) {
			return ErrUnverified
		}
		return nil
	}}}}
	target, err := s.Bind(dir, d, suite)
	if err != nil {
		t.Fatal(err)
	}
	review, err := target.Prepare(t.Context(), remote)
	if err != nil || !review.Evidence.Passed() {
		t.Fatal("bad preparation", err)
	}
	return &scenario{s, target, dir, remote, review}
}
func (m *scenario) decide(t *testing.T, action string) (Receipt, error) {
	t.Helper()
	return m.target.Decide(t.Context(), m.review, m.review.ID(), action)
}
func (m *scenario) check(t *testing.T, done bool) {
	t.Helper()
	a, b := "my edit\n2\n3\n4\n", "before"
	if done {
		a, b = "my edit\n2\n3\nfour\n", "after"
	}
	if readFile(t, m.dir, "a.txt") != a || readFile(t, m.dir, "b.txt") != b || readFile(t, m.dir, "other.txt") != "user notes" {
		t.Fatal("wrong target contents")
	}
}
func TestReviewDecisionAndReceipt(t *testing.T) {
	job := change(t, "discovered", true, true)
	index := readFile(t, job.dir, ".git/index")
	job.check(t, false)
	if _, err := job.decide(t, "automatic"); !errors.Is(err, ErrApproval) {
		t.Fatal("discovered auto-applied", err)
	}
	if _, err := job.target.Decide(t.Context(), job.review, "stale", "approve"); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	job.check(t, false)
	receipt, err := job.decide(t, "approve")
	if err != nil || receipt.State != "applied" || receipt.Completed != 2 {
		t.Fatal(receipt, err)
	}
	job.check(t, true)
	if readFile(t, job.dir, ".git/index") != index {
		t.Fatal("index modified")
	}
	writeFile(t, job.dir, "b.txt", "later")
	replay, err := job.decide(t, "approve")
	if err != nil || replay != receipt || readFile(t, job.dir, "b.txt") != "later" {
		t.Fatal("duplicate approval", err)
	}
	if _, err = job.decide(t, "reject"); !errors.Is(err, ErrChanged) {
		t.Fatal("decision reversed")
	}
	previous := working(t, job.store, receipt.Previous)
	if readFile(t, previous, "b.txt") != "before" {
		t.Fatal("backup lost")
	}
	denied := change(t, "requested", false, false)
	if v, e := denied.decide(t, "reject"); e != nil || v.State != "rejected" {
		t.Fatal(e)
	}
	if _, err = denied.decide(t, "approve"); !errors.Is(err, ErrChanged) {
		t.Fatal("reopened rejection")
	}
	denied.check(t, false)
}
func TestConcurrentDeliveryReusesOneReceipt(t *testing.T) {
	m := change(t, "requested", true, false)
	var wg sync.WaitGroup
	var done [5]Receipt
	var failures [5]error
	for n := range done {
		wg.Go(func() { done[n], failures[n] = m.target.Decide(t.Context(), m.review, m.review.ID(), "automatic") })
	}
	wg.Wait()
	for n, r := range done {
		if failures[n] != nil || r != done[0] || r.State != "applied" || r.Completed != 2 {
			t.Fatal(n, r, failures[n])
		}
	}
	m.check(t, true)
}

var crashed = errors.New("simulated stop")

func (m *scenario) interrupt(phase string) {
	m.target.interrupt = func(at string, index int) error {
		if at == phase {
			return crashed
		}
		return nil
	}
}
func (m *scenario) restart(t *testing.T) {
	t.Helper()
	parent, scope := filepath.Dir(m.store.dir), m.store.scope
	if err := m.store.Close(); err != nil {
		t.Fatal(err)
	}
	s, err := Open(parent, scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	m.store = s
	m.target, err = s.Bind(m.dir, m.target.delivery, m.target.suite)
	if err != nil {
		t.Fatal(err)
	}
}
func TestJournalRestarts(t *testing.T) {
	for _, phase := range []string{"staged", "moved", "linked", "item", "receipt"} {
		t.Run(phase, func(t *testing.T) {
			m := change(t, "requested", true, false)
			m.interrupt(phase)
			if _, err := m.decide(t, "automatic"); !errors.Is(err, crashed) {
				t.Fatal("not interrupted", err)
			}
			m.restart(t)
			r, err := m.decide(t, "automatic")
			if err != nil || r.State != "applied" || r.Completed != 2 {
				t.Fatal("no recovery", phase, r, err)
			}
			m.check(t, true)
		})
	}
}
func TestUnexpectedChangesStopWriteback(t *testing.T) {
	for _, phase := range []string{"before", "staged", "moved", "linked", "item", "publishing"} {
		t.Run(phase, func(t *testing.T) {
			m := change(t, "requested", true, false)
			path := "a.txt"
			if phase != "before" {
				m.interrupt(phase)
				if _, err := m.decide(t, "automatic"); !errors.Is(err, crashed) {
					t.Fatal(err)
				}
				m.restart(t)
			}
			if phase == "item" {
				path = "b.txt"
			}
			if phase != "publishing" {
				writeFile(t, m.dir, path, "user won")
			}
			if _, err := m.decide(t, "automatic"); err == nil {
				t.Fatal("unsafe retry")
			}
			if phase == "publishing" {
				if _, err := os.Lstat(filepath.Join(m.dir, path)); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("ambiguous link replayed")
				}
				j, err := m.target.load()
				if err != nil {
					t.Fatal(err)
				}
				if !strings.HasPrefix(readFile(t, m.dir, ".phuket-apply-"+j.Folder+"/old-0"), "my edit") {
					t.Fatal("lost backup")
				}
			} else if got := readFile(t, m.dir, path); got != "user won" {
				t.Fatal("concurrent user edit lost", got)
			}
		})
	}
}
func TestAdditionRemovalAndPermissionBoundaries(t *testing.T) {
	s := storage(t, NewScope())
	dir := t.TempDir()
	writeFile(t, dir, "remove.txt", "old")
	base := manifest(t, s, dir, Options{})
	work := working(t, s, base)
	writeFile(t, work, "src/new.txt", "new")
	if err := os.Remove(filepath.Join(work, "remove.txt")); err != nil {
		t.Fatal(err)
	}
	remote := after(t, s, base, work, Options{})
	d := Delivery{ID: NewScope(), Origin: "requested", Auto: true, Start: base, Writable: []string{"remove.txt", "src/new.txt"}}
	for _, tc := range []struct {
		suite Suite
		ok    bool
	}{
		{Suite{}, false},
		{Suite{Version: "v1", Checks: []Check{{"failing", nil, func(context.Context, Reader) error { return ErrUnverified }}}}, false},
		{Suite{Version: "v2", Checks: []Check{{"test", nil, pass}}}, true},
	} {
		target, err := s.Bind(dir, d, tc.suite)
		if err != nil {
			t.Fatal(err)
		}
		review, err := target.Prepare(t.Context(), remote)
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := target.Decide(t.Context(), review, review.ID(), "automatic")
		if tc.ok {
			if err != nil || receipt.State != "applied" {
				t.Fatal(receipt, err)
			}
		} else if !errors.Is(err, ErrUnverified) || readFile(t, dir, "remove.txt") != "old" {
			t.Fatal("unchecked write")
		}
	}
	if readFile(t, dir, "src/new.txt") != "new" {
		t.Fatal("not created")
	}
	if _, err := os.Lstat(filepath.Join(dir, "remove.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("not removed")
	}
}

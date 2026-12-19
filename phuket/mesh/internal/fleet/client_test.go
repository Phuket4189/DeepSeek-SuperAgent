package fleet

import (
	"errors"
	"testing"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
	"google.golang.org/protobuf/proto"
)

func cycle(t *testing.T, core, s *Store, os string, lost bool) (*wire.Request, *wire.Response) {
	t.Helper()
	r, err := s.Next(capability(os, s.Identity.Membership.Tools))
	if err != nil {
		t.Fatal(err)
	}
	response := exchange(t, core, s, r)
	if !lost {
		if _, err = s.Apply(r, response, time.Millisecond); err != nil {
			t.Fatal(err)
		}
	}
	return r, response
}
func reopen(t *testing.T, s *Store) *Store {
	t.Helper()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	return openDevice(t, s.Identity)
}
func TestOutboxIntervals(t *testing.T) {
	core := coordinator(t)
	win := enroll(t, core, "Windows", tools)
	linux := enroll(t, core, "Linux", tools)
	in := order(win).GetSubmit().Input
	id := task.ID()
	if _, err := win.Submit(id, in, false, nil); !errors.Is(err, ErrNoRoster) {
		t.Fatal("unknown audience", err)
	}
	cycle(t, core, core, "darwin", false)
	cycle(t, core, linux, "linux", false)
	cycle(t, core, win, "windows", false)
	// The origin is offline. Add another member before delivering its queued task.
	if _, err := win.Submit(id, in, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := win.Submit(id, in, false, nil); err != nil {
		t.Fatal("could not resend")
	}
	if _, err := win.Submit(id, in, true, nil); !errors.Is(err, ErrStale) {
		t.Fatal("changed idempotent input")
	}
	status, err := win.Status()
	if err != nil || len(status.Tasks) != 0 || status.Waiting != 1 {
		t.Fatal("pending not distinguished from committed", err)
	}
	newcomer := enroll(t, core, "Linux second", tools)
	cycle(t, core, newcomer, "linux", false)
	win = reopen(t, win)
	req, submitted := cycle(t, core, win, "windows", true)
	if len(req.GetSubmit().GetAudience()) != 3 || submitted.View.Executor != linux.Identity.Card.ID {
		t.Fatal("scope expanded")
	}
	win = reopen(t, win)
	again, v := cycle(t, core, win, "windows", false)
	if req.Command != again.Command || !proto.Equal(v.View, submitted.View) {
		t.Fatal("duplicate submit")
	}
	cycle(t, core, linux, "linux", false)
	linux = reopen(t, linux)
	accept, accepted := cycle(t, core, linux, "linux", true)
	if accept.GetAccept() == nil || accepted.Work.GetInput() == nil {
		t.Fatal("missing acceptance")
	}
	linux = reopen(t, linux)
	a, _ := cycle(t, core, linux, "linux", false)
	if !proto.Equal(accept, a) {
		t.Fatal("changed acceptance on replay")
	}
	linux = reopen(t, linux)
	finish, done := cycle(t, core, linux, "linux", true)
	if finish.GetFinish() == nil || done.View.State != "ready" {
		t.Fatal("missing finish")
	}
	core = reopen(t, core)
	linux = reopen(t, linux)
	f, replay := cycle(t, core, linux, "linux", false)
	if !proto.Equal(f, finish) || !proto.Equal(done.View, replay.View) {
		t.Fatal("repeat execution")
	}
	cycle(t, core, core, "darwin", false)
	cycle(t, core, win, "windows", false)
	for _, client := range []*Store{win, linux, core} {
		v, err := client.View(id)
		if err != nil || !proto.Equal(v, done.View) {
			t.Fatal("different reports", err)
		}
		status, err := client.Status()
		if err != nil || len(status.Tasks) != 1 || status.Waiting != 0 || status.Tasks[0].Report != "" {
			t.Fatal("inconsistent local feed")
		}
		var packets int
		if err = client.db.QueryRow("SELECT count(*) FROM outbox WHERE packet IS NOT NULL").Scan(&packets); err != nil || packets != 0 {
			t.Fatal("acked data retained")
		}
	}
	cycle(t, core, newcomer, "linux", false)
	if v, err := newcomer.View(id); v != nil || err == nil {
		t.Fatal("new Linux inherited task")
	}
	var n int
	if err = core.db.QueryRow("SELECT count(*) FROM events WHERE task=? AND state='ready'", id).Scan(&n); err != nil || n != 1 {
		t.Fatal("duplicate delivery")
	}
}
func TestLocalConsentAndOfflineControl(t *testing.T) {
	core := coordinator(t)
	remote := enroll(t, core, "Linux", tools)
	cycle(t, core, remote, "linux", false)
	cycle(t, core, core, "darwin", false)
	in := order(core).GetSubmit().Input
	own := &wire.Audience{Device: core.Identity.Card.ID, Grant: core.Identity.Membership.Grant}
	if _, err := core.Submit("", in, true, []*wire.Audience{}); err == nil {
		t.Fatal("empty audience")
	}
	id, err := core.Submit("", in, true, []*wire.Audience{own})
	if err != nil {
		t.Fatal(err)
	}
	_, accepted := cycle(t, core, core, "darwin", false)
	if accepted.View.State != "paused" {
		t.Fatal("not paused")
	}
	cycle(t, core, remote, "linux", false)
	if _, err = remote.View(id); err == nil {
		t.Fatal("outside audience")
	}
	if _, err = core.Control(id, 1, "resume"); err != nil {
		t.Fatal(err)
	}
	_, res := cycle(t, core, core, "darwin", false)
	if res.View.State != "waiting" {
		t.Fatal("unexpected worker")
	}
	if _, err = core.Control(id, res.View.Revision, "cancel"); err != nil {
		t.Fatal(err)
	}
	core = reopen(t, core)
	_, out := cycle(t, core, core, "darwin", false)
	if out.View.State != "cancelled" {
		t.Fatal("cancel lost")
	}
}
func TestNoRunWithoutLocalAcceptance(t *testing.T) {
	core, worker, _, w := preparation(t)
	req := packet(worker, "linux")
	r := exchange(t, core, worker, req)
	if !proto.Equal(w, r.Work) {
		t.Fatal("fixture")
	}
	if _, err := worker.Apply(req, r, time.Millisecond); !errors.Is(err, ErrDenied) {
		t.Fatal("missing local consent", err)
	}
	if state, err := worker.Status(); err != nil || state.Cursor != 0 || state.Waiting != 0 {
		t.Fatal("rollback incomplete")
	}
}

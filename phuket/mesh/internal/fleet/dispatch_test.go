package fleet

import (
	"errors"
	"strings"
	"testing"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/route"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
	"google.golang.org/protobuf/proto"
)

func packet(s *Store, os string) *wire.Request {
	m := s.Identity.Membership
	return &wire.Request{Major: wire.Major, Workspace: m.Workspace, Core: m.Core.ID, Grant: m.Grant, Capability: capability(os, m.Tools)}
}
func exchange(t *testing.T, core, from *Store, c *wire.Request) *wire.Response {
	t.Helper()
	r, err := core.Exchange(from.Identity.Card.ID, from.Identity.Card.DER, c)
	if err != nil {
		t.Fatal(err)
	}
	if r.Acknowledged != c.Command || r.Grant != c.Grant || !wire.Known(r) {
		t.Fatal("missing reply")
	}
	return r
}
func order(origin *Store, all ...*Store) *wire.Request {
	body := "id,total\nprivate-row,22\nb,14\nc,10\n"
	r := packet(origin, "darwin")
	r.Command = task.ID()
	sub := &wire.Submit{Task: task.ID(), Input: &wire.Input{Goal: "统计", Tool: "analyze", TargetOs: "linux", Filename: "a.csv", Body: []byte(body), Sha256: task.SHA(body)}}
	for _, device := range all {
		sub.Audience = append(sub.Audience, &wire.Audience{Device: device.Identity.Card.ID, Grant: device.Identity.Membership.Grant})
	}
	r.Operation = &wire.Request_Submit{Submit: sub}
	return r
}
func preparation(t *testing.T) (*Store, *Store, *wire.Request, *wire.Work) {
	t.Helper()
	core := coordinator(t)
	linux := enroll(t, core, "Linux", tools)
	exchange(t, core, linux, packet(linux, "linux"))
	sub := order(core, core, linux)
	first := exchange(t, core, core, sub)
	if first.Work != nil || first.View == nil || first.View.State != "offered" || first.View.Executor != linux.Identity.Card.ID || first.Rejection != "" {
		t.Fatal("dispatch failed", first)
	}
	again := exchange(t, core, core, sub)
	if !proto.Equal(again.View, first.View) {
		t.Fatal("lost submit ack caused redispatch")
	}
	conflict := proto.Clone(sub).(*wire.Request)
	conflict.GetSubmit().Input.Goal = "changed"
	if exchange(t, core, core, conflict).Rejection == "" {
		t.Fatal("id collision")
	}
	offer := exchange(t, core, linux, packet(linux, "linux"))
	if offer.Work == nil || offer.Work.Input != nil || strings.Contains(offer.String(), "private-row") {
		t.Fatal("raw file before acceptance")
	}
	req := packet(linux, "linux")
	req.Command = task.ID()
	req.Operation = &wire.Request_Accept{Accept: offer.Work.Assignment}
	ack := exchange(t, core, linux, req)
	if ack.Rejection != "" || ack.Work.Input == nil || ack.View.State != "running" {
		t.Fatal("no snapshot")
	}
	return core, linux, sub, ack.Work
}
func complete(worker *Store, w *wire.Work) *wire.Request {
	req := packet(worker, "linux")
	req.Command = task.ID()
	req.Operation = &wire.Request_Finish{Finish: route.Finish(w, req.Capability)}
	return req
}
func TestFinishCanLoseResponseButNeverRepeat(t *testing.T) {
	core, worker, _, w := preparation(t)
	req := complete(worker, w)
	r := exchange(t, core, worker, req)
	if r.View.State != "ready" || r.Work != nil || !strings.Contains(r.View.Report, "| 46 |") || strings.Contains(r.String(), "private-row") {
		t.Fatal("failed verification")
	}
	id := core.Identity
	core.Close()
	core = openDevice(t, id)
	replay := exchange(t, core, worker, req)
	if replay.Rejection != "" || !proto.Equal(r.View, replay.View) {
		t.Fatal("lost receipt")
	}
	restored := exchange(t, core, core, packet(core, "darwin"))
	if !proto.Equal(r.View, restored.View) {
		t.Fatal("wrong view")
	}
	next := packet(worker, "linux")
	next.After = r.Cursor
	if exchange(t, core, worker, next).View != nil {
		t.Fatal("stale cursor")
	}
	newcomer := enroll(t, core, "Linux", tools)
	if got := exchange(t, core, newcomer, packet(newcomer, "linux")); got.Work != nil || got.View != nil || strings.Contains(got.String(), "统计") {
		t.Fatal("newcomer inherited history")
	}
}
func TestPauseCancelLateLease(t *testing.T) {
	for _, action := range []string{"pause", "cancel", "expire", "revoke", "tamper"} {
		t.Run(action, func(t *testing.T) {
			core, worker, _, w := preparation(t)
			result := complete(worker, w)
			switch action {
			case "pause", "cancel":
				v := exchange(t, core, core, packet(core, "darwin")).View
				req := packet(core, "darwin")
				req.Command = task.ID()
				req.Operation = &wire.Request_Control{Control: &wire.Control{Task: v.Task, Action: action, ExpectedRevision: v.Revision}}
				stolen := packet(worker, "linux")
				stolen.Command = task.ID()
				stolen.Operation = req.Operation
				if exchange(t, core, worker, stolen).Rejection == "" {
					t.Fatal("peer controlled origin")
				}
				if exchange(t, core, core, req).Rejection != "" {
					t.Fatal("origin rejected")
				}
			case "expire":
				core.now = func() int64 { return w.LeaseUntilMs + 1 }
				exchange(t, core, core, packet(core, "darwin"))
			case "revoke":
				if err := core.Revoke(worker.Identity.Card.ID, worker.Identity.Membership.Grant); err != nil {
					t.Fatal(err)
				}
				if _, err := core.Exchange(worker.Identity.Card.ID, worker.Identity.Card.DER, result); !errors.Is(err, ErrDenied) {
					t.Fatal("revoked worker delivered")
				}
				v := exchange(t, core, core, packet(core, "darwin")).View
				if v.Report != "" || v.State != "waiting" {
					t.Fatal("out of scope retry")
				}
				return
			case "tamper":
				f := result.GetFinish()
				f.Report = strings.Replace(f.Report, "| 46 |", "| 36 |", 1)
				f.Digest = task.SHA(f.Report)
			}
			got := exchange(t, core, worker, result)
			if got.Rejection == "" || got.View.Report != "" || got.View.State == "ready" || got.View.Attempt == w.Assignment.Attempt && got.View.State == "running" {
				t.Fatal("stale delivery accepted")
			}
			if action == "pause" {
				req := packet(core, "darwin")
				req.Command = task.ID()
				req.Operation = &wire.Request_Control{Control: &wire.Control{Task: got.View.Task, Action: "resume", ExpectedRevision: got.View.Revision}}
				q := exchange(t, core, core, req)
				if q.View.State != "offered" || q.View.Attempt == w.Assignment.Attempt {
					t.Fatal("unsafe resume")
				}
			}
		})
	}
}
func TestAuthorizedReassignmentAndFrozenAudience(t *testing.T) {
	core := coordinator(t)
	a, b := enroll(t, core, "Linux A", tools), enroll(t, core, "Linux B", tools)
	x := packet(a, "linux")
	x.Capability.AvailableMib = 9300
	exchange(t, core, a, x)
	exchange(t, core, b, packet(b, "linux"))
	submit := order(core, core, a, b)
	if v := exchange(t, core, core, submit).View; v.Executor != a.Identity.Card.ID {
		t.Fatal("wrong choice")
	}
	c := enroll(t, core, "Linux C", tools)
	fresh := packet(c, "linux")
	fresh.Capability.AvailableMib = 16000
	if v := exchange(t, core, c, fresh); v.View != nil || v.Work != nil {
		t.Fatal("new Linux received file")
	}
	if err := core.Revoke(a.Identity.Card.ID, a.Identity.Membership.Grant); err != nil {
		t.Fatal(err)
	}
	v := exchange(t, core, b, packet(b, "linux"))
	if v.Work == nil || v.View.Executor != b.Identity.Card.ID || len(v.View.Candidates) != 2 {
		t.Fatal("did not keep frozen audience")
	}
	if _, err := core.Enroll(a.Identity.Card, a.Identity.Card.ID, tools); err != nil {
		t.Fatal(err)
	}
	if _, err := core.Exchange(a.Identity.Card.ID, a.Identity.Card.DER, x); !errors.Is(err, ErrDenied) {
		t.Fatal("old grant")
	}
}
func TestUntrustedEnvelope(t *testing.T) {
	core := coordinator(t)
	for _, edit := range []func(*wire.Request){
		func(c *wire.Request) { c.Major++ }, func(c *wire.Request) { c.Grant = task.ID() },
		func(c *wire.Request) { c.Core = "other" }, func(c *wire.Request) { c.Workspace = "other" },
		func(c *wire.Request) { c.Capability.CpuPercent = 120 }, func(c *wire.Request) { c.Command = task.ID() },
	} {
		c := packet(core, "darwin")
		edit(c)
		if _, err := core.Exchange(core.Identity.Card.ID, core.Identity.Card.DER, c); err == nil {
			t.Fatal("bad envelope")
		}
	}
}

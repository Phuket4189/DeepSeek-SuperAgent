package coord

import (
	"encoding/json"
	"reflect"
	"testing"
)

func example() *State {
	return New(Config{Group: "g", Members: []Member{
		{ID: "a", Model: true, Kernel: "codex"},
		{ID: "b", Model: true, Kernel: Builtin},
		{ID: "c", Review: true},
	}, Priority: []string{"a", "b"}})
}
func TestPriorityRequiresFixedQuorum(t *testing.T) {
	c := example().Config
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		ids  []string
		want string
	}{
		{[]string{"b", "a", "c"}, "a"}, {[]string{"c", "b"}, "b"},
		{[]string{"b"}, ""}, {[]string{"b", "b"}, ""}, {[]string{"a", "other"}, ""},
	} {
		if c.Choose(tt.ids) != tt.want {
			t.Errorf("wrong selection for %v", tt.ids)
		}
	}
	c.Priority = []string{"c", "c"}
	if c.Validate() == nil {
		t.Fatal("duplicate priority")
	}
}
func check(t *testing.T, s *State, c Command, want string) Result {
	t.Helper()
	data, _ := json.Marshal(s)
	result := s.Apply(c, uint64(len(s.Events)+1))
	if result.Code != want {
		t.Fatalf("%s: got %s want %s", c.Op, result.Code, want)
	}
	if want != "OK" || result.Replay {
		after, _ := json.Marshal(s)
		if !reflect.DeepEqual(data, after) {
			t.Fatalf("replay or refusal changed state: %s", c.Op)
		}
	}
	return result
}
func build(s *State, op, actor string) Command {
	task := s.Tasks["order"]
	return Command{V: Protocol, Group: s.Config.Group, BaseIndex: s.LastIndex(), ID: op + "-1", Actor: actor, Op: op,
		Epoch: s.Epoch, Task: "order", Revision: task.Revision, Input: "input", Destination: "c",
		Attempt: "run1", Checkpoint: "sum=36", Review: task.Review, Change: "patch", Effect: task.Effect}
}
func setup(t *testing.T) *State {
	t.Helper()
	s := example()
	promotion := build(s, "promote", "c")
	promotion.Ready = []string{"b", "c", "a"}
	check(t, s, promotion, "OK")
	for _, op := range []string{"open", "start", "checkpoint"} {
		check(t, s, build(s, op, "a"), "OK")
	}
	return s
}
func TestTakeoverCannotInheritOldWorkerOrLogin(t *testing.T) {
	s := setup(t)
	stale := build(s, "draft", "a")
	c := build(s, "promote", "b")
	c.Ready = []string{"b", "c"}
	lagged := c
	lagged.BaseIndex--
	check(t, s, lagged, "STALE_ROSTER_VIEW")
	check(t, s, c, "OK")
	check(t, s, stale, "STALE_EPOCH")
	check(t, s, build(s, "draft", "a"), "NOT_CORE")
	check(t, s, build(s, "draft", "b"), "STALE_ATTEMPT")
	start := build(s, "start", "b")
	start.Attempt = "run2"
	start.Input = "other"
	check(t, s, start, "MISSING_INPUT")
	start.Input = "input"
	check(t, s, start, "OK")
	if s.Tasks["order"].Kernel != Builtin || s.Tasks["order"].Checkpoint != "sum=36" {
		t.Fatal("lost checkpoint or inherited kernel")
	}
	c = build(s, "draft", "b")
	c.Attempt = "run2"
	check(t, s, c, "OK")
}
func TestApprovalAndEffectLifecycle(t *testing.T) {
	for _, decision := range []string{"approve", "reject", "cancel"} {
		t.Run(decision, func(t *testing.T) {
			s := setup(t)
			check(t, s, build(s, "draft", "a"), "OK")
			check(t, s, build(s, "approve", "b"), "NOT_REVIEWER")
			c := build(s, "approve", "c")
			c.Change = "other"
			check(t, s, c, "REVIEW_STALE")
			c = build(s, decision, "c")
			check(t, s, c, "OK")
			if !check(t, s, c, "OK").Replay {
				t.Fatal("duplicate not acknowledged")
			}
			c.Change = "other"
			check(t, s, c, "ID_CONFLICT")
			claim := build(s, "claim", "c")
			if decision != "approve" {
				check(t, s, claim, "WRONG_EFFECT")
				c = build(s, "approve", "c")
				c.ID = "late"
				check(t, s, c, "NOT_PENDING")
				return
			}
			check(t, s, build(s, "claim", "a"), "NOT_TARGET")
			check(t, s, claim, "OK")
			if !check(t, s, claim, "OK").Replay {
				t.Fatal("duplicate claim")
			}
			c = build(s, "claim", "c")
			c.ID = "again"
			check(t, s, c, "NOT_APPROVED")
			check(t, s, build(s, "unknown", "c"), "OK")
			c = build(s, "receipt", "c")
			c.Receipt = "receipt-1"
			check(t, s, c, "OK")
			if s.Tasks["order"].Phase != "done" {
				t.Fatal("receipt lost")
			}
		})
	}
}
func TestNoAuthorityFromRoleOrEnvelopeAlone(t *testing.T) {
	s := setup(t)
	c := build(s, "draft", "a")
	c.Group = "other"
	check(t, s, c, "BAD_ENVELOPE")
	c = build(s, "draft", "a")
	c.V++
	check(t, s, c, "BAD_ENVELOPE")
	c = build(s, "draft", "a")
	c.Revision--
	check(t, s, c, "STALE_REVISION")
	c = build(s, "draft", "a")
	c.Checkpoint = "changed"
	check(t, s, c, "MISSING_EVIDENCE")
	c = build(s, "approve", "stranger")
	check(t, s, c, "NOT_MEMBER")
	s.Config.Priority = []string{"c", "a"}
	c = build(s, "promote", "c")
	c.ID = "p2"
	c.Ready = []string{"b", "c"}
	check(t, s, c, "OK")
	c = build(s, "start", "c")
	c.Attempt = "run2"
	check(t, s, c, "MODEL_UNAVAILABLE")
}

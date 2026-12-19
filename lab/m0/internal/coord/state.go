// Package coord contains the M0 deterministic, replicated coordination rules.
// It does no I/O. The lab has a fixed membership and synthetic user actions.
package coord

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
)

const Protocol = 1
const Builtin = "phuket"

type Member struct {
	ID     string `json:"id"`
	Model  bool   `json:"model"`
	Review bool   `json:"review"`
	Kernel string `json:"kernel"`
}

type Config struct {
	Group    string   `json:"group"`
	Members  []Member `json:"members"`
	Priority []string `json:"priority"`
}

func (c Config) Member(id string) (Member, bool) {
	for _, m := range c.Members {
		if m.ID == id {
			return m, true
		}
	}
	return Member{}, false
}
func (c Config) Validate() error {
	if c.Group == "" || len(c.Members) == 0 || len(c.Priority) == 0 {
		return errors.New("empty group, members or priority")
	}
	ids := map[string]bool{}
	for _, m := range c.Members {
		if m.ID == "" || ids[m.ID] {
			return errors.New("invalid voter identity")
		}
		ids[m.ID] = true
	}
	for _, id := range c.Priority {
		if !ids[id] {
			return errors.New("duplicate or unknown candidate")
		}
		delete(ids, id)
	}
	return nil
}

// Choose filters the user order by eligible, caught-up members. Neither the
// Raft leader nor the current number of online peers determines the quorum.
func (c Config) Choose(ready []string) string {
	seen := map[string]bool{}
	for _, id := range ready {
		if _, ok := c.Member(id); !ok || seen[id] {
			return ""
		}
		seen[id] = true
	}
	if len(seen) <= len(c.Members)/2 {
		return ""
	}
	for _, id := range c.Priority {
		if seen[id] {
			return id
		}
	}
	return ""
}

type Task struct {
	AttemptEpoch uint64 `json:"attempt_epoch,omitempty"`
	ID           string `json:"id"`
	Revision     uint64 `json:"revision"`
	Phase        string `json:"phase"`
	Input        string `json:"input"`
	Destination  string `json:"destination"`
	Kernel       string `json:"kernel"`
	Attempt      string `json:"attempt,omitempty"`
	Checkpoint   string `json:"checkpoint,omitempty"`
	Change       string `json:"change,omitempty"`
	Review       string `json:"review,omitempty"`
	DecidedBy    string `json:"decided_by,omitempty"`
	Effect       string `json:"effect,omitempty"`
	Receipt      string `json:"receipt,omitempty"`
}

type Command struct {
	BaseIndex   uint64   `json:"base_index,omitempty"`
	V           int      `json:"v"`
	Group       string   `json:"group"`
	ID          string   `json:"id"`
	Op          string   `json:"op"`
	Actor       string   `json:"actor"`
	Epoch       uint64   `json:"epoch"`
	Ready       []string `json:"ready,omitempty"`
	Task        string   `json:"task,omitempty"`
	Revision    uint64   `json:"revision,omitempty"`
	Input       string   `json:"input,omitempty"`
	Destination string   `json:"destination,omitempty"`
	Attempt     string   `json:"attempt,omitempty"`
	Checkpoint  string   `json:"checkpoint,omitempty"`
	Change      string   `json:"change,omitempty"`
	Review      string   `json:"review,omitempty"`
	Effect      string   `json:"effect,omitempty"`
	Receipt     string   `json:"receipt,omitempty"`
}

type Result struct {
	Code     string `json:"code"`
	Epoch    uint64 `json:"epoch"`
	Revision uint64 `json:"revision,omitempty"`
	Replay   bool   `json:"replay,omitempty"`
}

type Recorded struct {
	Fingerprint string
	Result      Result
}

type Event struct {
	Index uint64 `json:"index"`
	Epoch uint64 `json:"epoch"`
	Actor string `json:"actor"`
	Op    string `json:"op"`
	Task  string `json:"task,omitempty"`
	Phase string `json:"phase,omitempty"`
}

type State struct {
	Config   Config              `json:"config"`
	Core     string              `json:"core"`
	Epoch    uint64              `json:"epoch"`
	Tasks    map[string]Task     `json:"tasks"`
	Commands map[string]Recorded `json:"commands"`
	Events   []Event             `json:"events"`
}

func New(c Config) *State {
	return &State{Config: c, Tasks: map[string]Task{}, Commands: map[string]Recorded{}}
}

// Digest is only an identity for lab values. It conveys no authority.
func Digest(values ...string) string {
	b, _ := json.Marshal(values)
	d := sha256.Sum256(b)
	return hex.EncodeToString(d[:])
}

func (s *State) Apply(c Command, index uint64) Result {
	fail := func(reason string) Result { return Result{Code: reason, Epoch: s.Epoch} }
	if c.V != Protocol || c.Group != s.Config.Group || c.ID == "" {
		return fail("BAD_ENVELOPE")
	}
	m, ok := s.Config.Member(c.Actor)
	if !ok {
		return fail("NOT_MEMBER")
	}
	if c.Epoch != s.Epoch {
		return fail("STALE_EPOCH")
	}
	data, _ := json.Marshal(c)
	fingerprint := Digest(string(data))
	key := Digest(c.Actor, c.ID)
	if old, ok := s.Commands[key]; ok {
		if old.Fingerprint != fingerprint {
			return fail("ID_CONFLICT")
		}
		r := old.Result
		r.Replay = true
		return r
	}
	var t Task
	if c.Op == "promote" {
		// Only the transport's Raft leader can propose this internal operation.
		if c.BaseIndex != s.LastIndex() {
			return fail("STALE_ROSTER_VIEW")
		}
		next := s.Config.Choose(c.Ready)
		if next == "" || next == s.Core || !slices.Contains(c.Ready, c.Actor) {
			return fail("NOT_ELIGIBLE")
		}
		s.Core = next
		s.Epoch++
	} else {
		if s.Core == "" || c.Task == "" {
			return fail("NOT_READY")
		}
		t = s.Tasks[c.Task]
		if t.Revision != c.Revision {
			return fail("STALE_REVISION")
		}
		if reason := s.step(&t, c, m); reason != "" {
			return fail(reason)
		}
		t.Revision++
		s.Tasks[c.Task] = t
	}
	r := Result{Code: "OK", Epoch: s.Epoch, Revision: t.Revision}
	s.Commands[key] = Recorded{fingerprint, r}
	s.Events = append(s.Events, Event{index, s.Epoch, c.Actor, c.Op, t.ID, t.Phase})
	return r
}

// LastIndex is the last accepted business event, excluding read fences and
// refused commands. A campaign cannot use health evidence from older work.
func (s *State) LastIndex() uint64 {
	if len(s.Events) == 0 {
		return 0
	}
	return s.Events[len(s.Events)-1].Index
}

func (s *State) step(t *Task, c Command, actor Member) string {
	switch c.Op {
	case "open", "start", "checkpoint", "draft":
		if c.Actor != s.Core {
			return "NOT_CORE"
		}
	case "approve", "reject", "cancel":
		if !actor.Review {
			return "NOT_REVIEWER"
		}
	case "claim", "receipt", "unknown", "conflict":
		if c.Actor != t.Destination {
			return "NOT_TARGET"
		}
		if c.Effect == "" || c.Effect != t.Effect || c.Change != t.Change || c.Review != t.Review {
			return "WRONG_EFFECT"
		}
	default:
		return "UNKNOWN_OP"
	}
	switch c.Op {
	case "open":
		if t.ID != "" || c.Input == "" {
			return "BAD_INPUT"
		}
		if _, ok := s.Config.Member(c.Destination); !ok {
			return "NOT_TARGET"
		}
		*t = Task{ID: c.Task, Phase: "planned", Input: c.Input, Destination: c.Destination, Kernel: actor.Kernel}
	case "start":
		if t.Phase != "planned" && t.Phase != "working" {
			return "BAD_PHASE"
		}
		if c.Input != t.Input || c.Input == "" {
			return "MISSING_INPUT"
		}
		if c.Attempt == "" || c.Attempt == t.Attempt {
			return "BAD_ATTEMPT"
		}
		if !actor.Model {
			return "MODEL_UNAVAILABLE"
		}
		if actor.Kernel != t.Kernel || t.Kernel == "" {
			t.Kernel = Builtin
		}
		t.Attempt = c.Attempt
		t.AttemptEpoch = c.Epoch
		t.Phase = "working"
	case "checkpoint", "draft":
		if t.Phase != "working" || c.Attempt != t.Attempt || c.Epoch != t.AttemptEpoch {
			return "STALE_ATTEMPT"
		}
		if c.Input != t.Input {
			return "MISSING_INPUT"
		}
		if c.Op == "checkpoint" {
			if c.Checkpoint == "" {
				return "BAD_CHECKPOINT"
			}
			t.Checkpoint = c.Checkpoint
		} else {
			if c.Change == "" || t.Checkpoint == "" || c.Checkpoint != t.Checkpoint {
				return "MISSING_EVIDENCE"
			}
			t.Phase = "review"
			t.Change = c.Change
			t.Review = Digest("review", c.Group, t.ID, t.Destination, t.Input, t.Change, t.Checkpoint)
		}
	case "approve", "reject":
		if t.Phase != "review" {
			return "NOT_PENDING"
		}
		if t.Review != c.Review || t.Change != c.Change {
			return "REVIEW_STALE"
		}
		t.DecidedBy = actor.ID
		t.Phase = "rejected"
		if c.Op == "approve" {
			t.Phase = "approved"
			t.Effect = Digest("write", t.Review)
		}
	case "cancel":
		if !slices.Contains([]string{"planned", "working", "review", "approved"}, t.Phase) {
			return "BAD_PHASE"
		}
		t.Phase = "cancelled"
	case "claim":
		if t.Phase != "approved" {
			return "NOT_APPROVED"
		}
		t.Phase = "claimed"
	case "unknown", "conflict":
		if t.Phase != "claimed" {
			return "BAD_PHASE"
		}
		t.Phase = c.Op
	case "receipt":
		if t.Phase != "claimed" && t.Phase != "unknown" {
			return "BAD_PHASE"
		}
		if c.Receipt == "" {
			return "MISSING_RECEIPT"
		}
		t.Phase = "done"
		t.Receipt = c.Receipt
	}
	return ""
}

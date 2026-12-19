// m0peer is a single-use test process driven by the M0 runner over pipes.
// No file path or network write service is exposed by the test protocol.
package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/lab/m0/internal/coord"
	"github.com/Phuket4189/DeepSeek-SuperAgent/lab/m0/internal/orders"
	"github.com/Phuket4189/DeepSeek-SuperAgent/lab/m0/internal/replica"
)

type request struct {
	Type     string        `json:"type"`
	Isolated bool          `json:"isolated"`
	Command  coord.Command `json:"cmd"`
	Fault    string        `json:"fault,omitempty"`
	Task     string        `json:"task,omitempty"`
	Reading  orders.View   `json:"reading,omitempty"`
}

type lab struct {
	id     string
	mesh   *replica.Mesh
	node   *replica.Node
	target *orders.Target
}

func code(s string) coord.Result { return coord.Result{Code: s} }

func (l *lab) record(t coord.Task, epoch uint64, op, proof string) coord.Result {
	return l.node.Commit(coord.Command{V: coord.Protocol, Group: l.node.View().State.Config.Group,
		ID: fmt.Sprintf("%s-%s-%d-%d", op, t.Effect, t.Revision, epoch), Op: op, Task: t.ID, Epoch: epoch,
		Revision: t.Revision, Effect: t.Effect, Change: t.Change, Review: t.Review, Receipt: proof})
}

// Recover by querying the sole target. Even if the old claim was committed
// before a crash, the new holder cannot blindly re-submit an external action.
func (l *lab) reconcile(id string) coord.Result {
	v := l.node.View().State
	t, ok := v.Tasks[id]
	if !ok || t.Destination != l.id {
		return code("NOT_TARGET")
	}
	if t.Phase == "done" {
		return code("ALREADY_DONE")
	}
	if t.Phase != "claimed" && t.Phase != "unknown" {
		return code("NOT_CLAIMED")
	}
	r, err := l.target.Probe(id)
	if err != nil {
		return code("UNCONFIRMED")
	}
	if r.Receipt != "" && r.Effect == t.Effect {
		return l.record(t, v.Epoch, "receipt", r.Receipt)
	}
	if t.Phase == "unknown" {
		return code("EFFECT_UNKNOWN")
	}
	if res := l.record(t, v.Epoch, "unknown", ""); res.Code != "OK" {
		return res
	}
	return code("EFFECT_UNKNOWN")
}

func (l *lab) deliver(c coord.Command, fault string) coord.Result {
	if !slices.Contains([]string{"", "before_claim", "after_claim", "after_write", "after_ack"}, fault) {
		return code("BAD_FAULT")
	}
	v := l.node.View().State
	t, ok := v.Tasks[c.Task]
	if !ok || t.Destination != l.id {
		return code("NOT_TARGET")
	}
	if t.Phase != "approved" {
		return code("NOT_APPROVED")
	}
	if fault == "before_claim" {
		os.Exit(71)
	}
	c.Op = "claim"
	answer := l.node.Commit(c)
	if answer.Code != "OK" {
		return answer
	}
	if answer.Replay {
		return code("ALREADY_CLAIMED")
	}
	if fault == "after_claim" {
		os.Exit(72)
	}
	// Wait for our own materialized state as well as the leader's acknowledgement.
	until := time.Now().Add(viewTimeout)
	for {
		v = l.node.View().State
		t = v.Tasks[c.Task]
		if v.Epoch != c.Epoch {
			return code("STALE_EPOCH")
		}
		if t.Revision >= answer.Revision {
			break
		}
		if time.Now().After(until) {
			return code("UNCONFIRMED")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if t.Phase != "claimed" || t.Effect != c.Effect || t.Revision != answer.Revision {
		return code("CLAIM_CHANGED")
	}
	receipt, err := l.target.Publish(t, v.Config.Group, l.id)
	if err != nil {
		if errors.Is(err, orders.ErrChanged) {
			if r := l.record(t, v.Epoch, "conflict", ""); r.Code != "OK" {
				return r
			}
			return code("TARGET_CHANGED")
		}
		if r := l.record(t, v.Epoch, "unknown", ""); r.Code != "OK" {
			return r
		}
		return code("EFFECT_UNKNOWN")
	}
	if fault == "after_write" {
		os.Exit(73)
	}
	result := l.record(t, v.Epoch, "receipt", receipt)
	if fault == "after_ack" && result.Code == "OK" {
		os.Exit(74)
	}
	return result
}

func (l *lab) operate(q request) any {
	c := q.Command
	switch q.Type {
	case "view":
		return l.node.View()
	case "confirm":
		view, err := l.node.Confirm()
		if err != nil {
			return code("UNCONFIRMED")
		}
		return view
	case "cut":
		l.mesh.Isolate(q.Isolated)
		return code("OK")
	case "snapshot":
		if err := l.node.Snapshot(); err != nil {
			return code("SNAPSHOT_UNAVAILABLE")
		}
		return code("OK")
	case "probe":
		v, err := l.target.Probe(q.Task)
		if err != nil {
			return code("PROBE_FAILED")
		}
		return v
	case "edit":
		if err := l.target.ExternalEdit(q.Task); err != nil {
			return code("FIXTURE_ERROR")
		}
		return code("OK")
	case "evidence":
		return orders.Rehearse()
	case "observe":
		// Synthetic sensor events are the sole source of tasks in this rehearsal.
		e := orders.Rehearse()
		if q.Reading.HTTP != 200 || q.Reading.Total == orders.Expected {
			return code("NO_INCIDENT")
		}
		if q.Reading.Input != e.Input || q.Reading.Total != 36 || q.Reading.Expected != orders.Expected {
			return code("BAD_SAMPLE")
		}
		c.Op = "open"
		c.Input = e.Input
		return l.node.Commit(c)
	case "commit":
		switch c.Op {
		case "start", "cancel", "approve", "reject":
		case "checkpoint":
			if c.Checkpoint != orders.Rehearse().Checkpoint {
				return code("BAD_CHECKPOINT")
			}
		case "draft":
			e := orders.Rehearse()
			if e.After != e.Cases || e.Input != c.Input || e.Checkpoint != c.Checkpoint || e.Change != c.Change {
				return code("INVALID_DRAFT")
			}
		default:
			return code("FORBIDDEN")
		}
		return l.node.Commit(c)
	case "deliver":
		return l.deliver(c, q.Fault)
	case "reconcile":
		return l.reconcile(q.Task)
	default:
		return code("BAD_REQUEST")
	}
}

var binder = replica.Bind
var viewTimeout = 1500 * time.Millisecond

func run() error {
	id := flag.String("id", "", "one-letter test identity")
	listen := flag.String("bind", "127.0.0.1:0", "private loopback address")
	flag.Parse()
	// The runner creates and owns this otherwise-empty temporary directory.
	marker, err := os.ReadFile(".m0-home")
	if err != nil || string(marker) != "synthetic-"+*id {
		return errors.New("requires a runner-created M0 directory")
	}
	mesh, err := binder(".", *id, *listen)
	if err != nil {
		return err
	}
	defer mesh.Close()
	input := bufio.NewReaderSize(os.Stdin, 128<<10)
	output := json.NewEncoder(os.Stdout)
	if err = output.Encode(mesh.Endpoint()); err != nil {
		return err
	}
	read := func(obj any) error {
		line, e := input.ReadSlice('\n')
		if e != nil {
			return e
		}
		return json.Unmarshal(line, obj)
	}
	var roster replica.Topology
	if err = read(&roster); err != nil {
		return err
	}
	n, err := replica.Start(".", mesh, roster)
	if err != nil {
		return err
	}
	defer n.Close()
	dest, err := orders.Open(".")
	if err != nil {
		return err
	}
	defer dest.Close()
	app := lab{*id, mesh, n, dest}
	if err = output.Encode(code("OK")); err != nil {
		return err
	}
	for {
		var q request
		if err = read(&q); err == io.EOF {
			return nil
		} else if err != nil {
			return err
		}
		if q.Type == "stop" {
			return output.Encode(code("OK"))
		}
		if err = output.Encode(app.operate(q)); err != nil {
			return err
		}
	}
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

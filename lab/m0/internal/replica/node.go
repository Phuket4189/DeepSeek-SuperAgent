package replica

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/lab/m0/internal/coord"
	"github.com/hashicorp/go-hclog"
	"github.com/hashicorp/raft"
	bolt "github.com/hashicorp/raft-boltdb/v2"
)

type Topology struct {
	Config coord.Config        `json:"config"`
	Peers  map[string]Endpoint `json:"peers"`
}
type Head struct {
	Index uint64 `json:"index"`
	Core  string `json:"core"`
	Epoch uint64 `json:"epoch"`
	Busy  bool   `json:"busy"`
}
type wireCall struct {
	Op  string        `json:"op"`
	Cmd coord.Command `json:"cmd"`
}
type reply struct {
	Result coord.Result `json:"result"`
	Head   Head         `json:"head"`
}
type Status struct {
	Leader  string       `json:"leader"`
	Role    string       `json:"role"`
	Applied uint64       `json:"applied"`
	State   *coord.State `json:"state"`
}
type Node struct {
	group     coord.Config
	mesh      *Mesh
	raft      *raft.Raft
	transport *raft.NetworkTransport
	db        *bolt.BoltStore
	fsm       *store
	stop      chan struct{}
	done      chan struct{}
}

func Start(dir string, m *Mesh, c Topology) (*Node, error) {
	if err := c.Config.Validate(); err != nil {
		return nil, err
	}
	if len(c.Config.Members) != len(c.Peers) {
		return nil, errors.New("bad cluster size")
	}
	var members raft.Configuration
	for _, v := range c.Config.Members {
		peer, ok := c.Peers[v.ID]
		if !ok {
			return nil, errors.New("missing voter")
		}
		members.Servers = append(members.Servers, raft.Server{ID: raft.ServerID(v.ID), Address: raft.ServerAddress(peer.Address), Suffrage: raft.Voter})
	}
	if err := m.configure(c.Peers); err != nil {
		return nil, err
	}
	// Reusing a home for a different group could silently reinterpret old logs.
	roster, _ := json.Marshal(c)
	path := filepath.Join(dir, "roster.json")
	old, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		e = os.WriteFile(path, roster, 0600)
	} else if e == nil && !bytes.Equal(old, roster) {
		e = errors.New("refusing changed roster on restart")
	}
	if e != nil {
		return nil, e
	}
	logger := hclog.NewNullLogger()
	conf := raft.DefaultConfig()
	conf.LocalID = raft.ServerID(m.id)
	conf.Logger = logger
	conf.HeartbeatTimeout = m.budget(360*time.Millisecond, 2800*time.Millisecond)
	conf.ElectionTimeout = m.budget(420*time.Millisecond, 3200*time.Millisecond)
	conf.LeaderLeaseTimeout = m.budget(190*time.Millisecond, 1700*time.Millisecond)
	conf.CommitTimeout = m.budget(14*time.Millisecond, 55*time.Millisecond)
	conf.TrailingLogs = 8
	snapshots, e := raft.NewFileSnapshotStoreWithLogger(dir, 2, logger)
	if e != nil {
		return nil, e
	}
	db, e := bolt.NewBoltStore(filepath.Join(dir, "raft.db"))
	if e != nil {
		return nil, e
	}
	transport := raft.NewNetworkTransportWithLogger(m, 3, m.budget(600*time.Millisecond, 5*time.Second), logger)
	defer func() {
		if e != nil {
			_ = transport.Close()
			_ = db.Close()
		}
	}()
	var existing bool
	existing, e = raft.HasExistingState(db, db, snapshots)
	if e != nil {
		return nil, e
	}
	if !existing {
		e = raft.BootstrapCluster(conf, db, db, snapshots, transport, members)
		if e != nil {
			return nil, e
		}
	}
	f := &store{state: coord.New(c.Config)}
	var r *raft.Raft
	r, e = raft.NewRaft(conf, f, db, db, snapshots, transport)
	if e != nil {
		return nil, e
	}
	n := &Node{group: c.Config, mesh: m, raft: r, transport: transport, db: db, fsm: f, stop: make(chan struct{}), done: make(chan struct{})}
	go m.serve(n.handle)
	go n.watch()
	return n, nil
}
func (n *Node) Close() error {
	close(n.stop)
	<-n.done
	shutdown := n.raft.Shutdown().Error()
	_ = n.transport.Close()
	return errors.Join(shutdown, n.db.Close())
}
func (n *Node) Snapshot() error { return n.raft.Snapshot().Error() }

// Confirm asks for a committed read fence. Two disconnected followers may
// agree with each other and still be behind a recently crashed leader.
func (n *Node) Confirm() (Status, error) {
	if err := n.raft.Barrier(n.mesh.budget(time.Second, 5*time.Second)).Error(); err != nil {
		return Status{}, err
	}
	return n.View(), nil
}

func (n *Node) View() Status {
	_, leader := n.raft.LeaderWithID()
	return Status{Leader: string(leader), Role: n.raft.State().String(), Applied: n.raft.AppliedIndex(), State: n.fsm.view()}
}
func (n *Node) apply(c coord.Command) coord.Result {
	if n.raft.State() != raft.Leader {
		return coord.Result{Code: "NO_LEADER"}
	}
	buf, _ := json.Marshal(c)
	future := n.raft.Apply(buf, n.mesh.budget(500*time.Millisecond, 4*time.Second))
	if err := future.Error(); err != nil {
		// Losing a response never establishes that a side effect did not happen.
		return coord.Result{Code: "UNCONFIRMED"}
	}
	return future.Response().(coord.Result)
}
func (n *Node) handle(actor string, q wireCall) reply {
	switch q.Op {
	case "head":
		return reply{Head: n.fsm.meta()}
	case "commit":
		if q.Cmd.Op != "promote" && q.Cmd.Actor == actor {
			return reply{Result: n.apply(q.Cmd)}
		}
	}
	return reply{Result: coord.Result{Code: "FORBIDDEN"}}
}
func (n *Node) Commit(c coord.Command) coord.Result {
	c.Actor = n.mesh.id
	q := wireCall{Op: "commit", Cmd: c}
	_, id := n.raft.LeaderWithID()
	if id == "" {
		return coord.Result{Code: "NO_LEADER"}
	}
	if string(id) == n.mesh.id {
		return n.handle(n.mesh.id, q).Result
	}
	r, e := n.mesh.rpc(string(id), q, n.mesh.budget(controlTimeout, 8*time.Second))
	if e != nil {
		return coord.Result{Code: "UNCONFIRMED"}
	}
	return r.Result
}

// Health data is sampled outside Apply. Only the replicated proposal selects
// a holder. A process that merely timed out cannot grant itself an epoch.
func (n *Node) ready(h Head) (eligible []string, holderSeen bool) {
	type probe struct {
		id   string
		head Head
		ok   bool
	}
	results := make(chan probe, len(n.group.Members))
	for _, v := range n.group.Members {
		if v.ID == n.mesh.id {
			results <- probe{v.ID, h, true}
			continue
		}
		go func(id string) {
			response, e := n.mesh.rpc(id, wireCall{Op: "head"}, n.mesh.budget(160*time.Millisecond, 3*time.Second))
			results <- probe{id, response.Head, e == nil}
		}(v.ID)
	}
	for range n.group.Members {
		r := <-results
		if !r.ok {
			continue
		}
		if r.id == h.Core {
			holderSeen = true
		}
		if r.head.Index == h.Index && r.head.Epoch == h.Epoch {
			eligible = append(eligible, r.id)
		}
	}
	slices.Sort(eligible)
	return
}

// The application coordinator can be a Raft follower. The ordered candidate
// list is never used to force a Raft election. No clock data is replicated.
func (n *Node) watch() {
	defer close(n.done)
	ticker := time.NewTicker(n.mesh.budget(120*time.Millisecond, 650*time.Millisecond))
	defer ticker.Stop()
	var last string
	var rounds int
	var term uint64
	for {
		select {
		case <-n.stop:
			return
		case <-ticker.C:
		}
		if n.raft.State() != raft.Leader {
			term = 0
			rounds = 0
			continue
		}
		current := n.raft.CurrentTerm()
		if term != current {
			if err := n.raft.Barrier(n.mesh.budget(time.Second, 5*time.Second)).Error(); err != nil {
				continue
			}
			term = current
			rounds = 0
		}
		h := n.fsm.meta()
		ready, seen := n.ready(h)
		next := n.group.Choose(ready)
		if next == "" || next == h.Core || h != n.fsm.meta() || n.raft.State() != raft.Leader {
			rounds = 0
			continue
		}
		// Do not preempt a live, busy holder or demote a merely lagging holder.
		if seen && (h.Busy || !slices.Contains(ready, h.Core)) {
			rounds = 0
			continue
		}
		if next != last {
			rounds = 0
			last = next
		}
		rounds++
		required := 3
		if seen {
			required = 7
		}
		if rounds < required {
			continue
		}
		n.apply(coord.Command{V: coord.Protocol, Group: n.group.Group, Op: "promote", Actor: n.mesh.id, BaseIndex: h.Index,
			ID: fmt.Sprintf("term/%d/%s/%d", h.Epoch+1, next, h.Index), Epoch: h.Epoch, Ready: ready})
		rounds = 0
	}
}

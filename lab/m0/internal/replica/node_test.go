package replica

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/lab/m0/internal/coord"
)

type fleet struct {
	Topology
	dirs  map[string]string
	nodes map[string]*Node
}

func newFleet(t *testing.T, ids ...string) *fleet {
	t.Helper()
	f := &fleet{Topology: Topology{Config: coord.Config{Group: "trial", Priority: ids}, Peers: map[string]Endpoint{}},
		dirs: map[string]string{}, nodes: map[string]*Node{}}
	meshes := map[string]*Mesh{}
	for _, id := range ids {
		f.dirs[id] = t.TempDir()
	}
	t.Cleanup(func() {
		for _, n := range f.nodes {
			if err := n.Close(); err != nil {
				t.Error(err)
			}
		}
	})
	for _, id := range ids {
		m, err := Bind(f.dirs[id], id, "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		meshes[id] = m
		f.Peers[id] = m.Endpoint()
		f.Config.Members = append(f.Config.Members, coord.Member{ID: id, Model: id != "c", Kernel: "phuket", Review: id == "c"})
	}
	for _, id := range ids {
		n, err := Start(f.dirs[id], meshes[id], f.Topology)
		if err != nil {
			t.Fatal(err)
		}
		f.nodes[id] = n
	}
	return f
}
func waitFor(t *testing.T, why string, check func() bool) {
	t.Helper()
	until := time.Now().Add(10 * time.Second)
	for time.Now().Before(until) {
		if check() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("wait timeout: %s", why)
}
func (f *fleet) converge(t *testing.T, core string, ids ...string) uint64 {
	t.Helper()
	var h Head
	waitFor(t, fmt.Sprint("core ", core, " at ", ids), func() bool {
		h = f.nodes[ids[0]].fsm.meta()
		if h.Core != core || h.Epoch == 0 {
			return false
		}
		for _, id := range ids {
			if f.nodes[id].fsm.meta() != h || f.nodes[id].View().Leader == "" {
				return false
			}
		}
		return true
	})
	return h.Epoch
}
func open(epoch uint64) coord.Command {
	return coord.Command{Group: "trial", V: 1, ID: "one", Op: "open", Task: "order", Destination: "a", Input: "snapshot", Epoch: epoch}
}
func TestIndependentPriorityAndPartition(t *testing.T) {
	t.Parallel()
	f := newFleet(t, "a", "b", "c")
	e := f.converge(t, "a", "a", "b", "c")
	a, b, c := f.nodes["a"], f.nodes["b"], f.nodes["c"]
	if r := a.Commit(open(e)); r.Code != "OK" {
		t.Fatal(r)
	}
	waitFor(t, "replicate open", func() bool { return c.View().State.Tasks["order"].Revision == 1 })
	a.mesh.Isolate(true)
	e2 := f.converge(t, "b", "b", "c")
	if e2 <= e {
		t.Fatal("takeover did not advance epoch")
	}
	if r := b.Commit(open(e)); r.Code != "STALE_EPOCH" {
		t.Fatal(r)
	}
	other := open(e2)
	other.Task = "not-assigned"
	if r := c.Commit(other); r.Code != "NOT_CORE" {
		t.Fatal(r)
	}
	if r := c.Commit(coord.Command{Op: "promote"}); r.Code != "FORBIDDEN" {
		t.Fatal(r)
	}
	b.mesh.Isolate(true)
	waitFor(t, "no majority", func() bool { return a.View().Leader == "" && b.View().Leader == "" && c.View().Leader == "" })
	if r := b.Commit(open(e2)); r.Code != "NO_LEADER" {
		t.Fatal(r)
	}
	for _, n := range f.nodes {
		n.mesh.Isolate(false)
	}
	e3 := f.converge(t, "a", "a", "b", "c")
	if e3 <= e2 {
		t.Fatal("rejoin did not create new epoch")
	}
	if !reflect.DeepEqual(a.View().State, b.View().State) || !reflect.DeepEqual(a.View().State, c.View().State) {
		t.Fatal("inconsistent materialized states")
	}
}
func TestSingleNodeRestartAndSnapshotReplay(t *testing.T) {
	t.Parallel()
	f := newFleet(t, "a")
	e := f.converge(t, "a", "a")
	a := f.nodes["a"]
	req := open(e)
	if r := a.Commit(req); r.Code != "OK" || r.Replay {
		t.Fatal(r)
	}
	if err := a.Snapshot(); err != nil {
		t.Fatal(err)
	}
	delete(f.nodes, "a")
	if e := a.Close(); e != nil {
		t.Fatal(e)
	}
	m, err := Bind(f.dirs["a"], "a", f.Peers["a"].Address)
	if err != nil {
		t.Fatal(err)
	}
	after, err := Start(f.dirs["a"], m, f.Topology)
	if err != nil {
		t.Fatal(err)
	}
	f.nodes["a"] = after
	f.converge(t, "a", "a")
	if r := after.Commit(req); r.Code != "OK" || !r.Replay {
		t.Fatal(r)
	}
	if len(after.View().State.Events) != 2 {
		t.Fatal("duplicate event")
	}
}
func TestTwoVotersCannotShrinkQuorum(t *testing.T) {
	t.Parallel()
	f := newFleet(t, "a", "b")
	epoch := f.converge(t, "a", "a", "b")
	a, b := f.nodes["a"], f.nodes["b"]
	a.mesh.Isolate(true)
	if r := a.Commit(open(epoch)); r.Code == "OK" {
		t.Fatal("isolated commit succeeded")
	}
	waitFor(t, "both lose quorum", func() bool { return a.View().Leader == "" && b.View().Leader == "" })
	if len(a.View().State.Tasks) != 0 || len(b.View().State.Tasks) != 0 {
		t.Fatal("uncommitted task visible")
	}
}
func TestBindRejectsNonLocal(t *testing.T) {
	if _, err := Bind(t.TempDir(), "a", "0.0.0.0:0"); err == nil {
		t.Fatal("public listener")
	}
}

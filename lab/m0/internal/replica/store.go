package replica

import (
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"sync"

	"github.com/Phuket4189/DeepSeek-SuperAgent/lab/m0/internal/coord"
	"github.com/hashicorp/raft"
)

type store struct {
	mu    sync.RWMutex
	state *coord.State
}

func (f *store) Apply(log *raft.Log) any {
	var c coord.Command
	if err := json.Unmarshal(log.Data, &c); err != nil {
		return coord.Result{Code: "MALFORMED"}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state.Apply(c, log.Index)
}
func (f *store) meta() Head {
	f.mu.RLock()
	defer f.mu.RUnlock()
	h := Head{Core: f.state.Core, Epoch: f.state.Epoch}
	if n := len(f.state.Events); n > 0 {
		h.Index = f.state.Events[n-1].Index
	}
	for _, v := range f.state.Tasks {
		if v.Phase == "working" || v.Phase == "claimed" || v.Phase == "unknown" {
			h.Busy = true
		}
	}
	return h
}
func (f *store) view() *coord.State {
	f.mu.RLock()
	defer f.mu.RUnlock()
	copy := *f.state
	copy.Tasks = make(map[string]coord.Task, len(f.state.Tasks))
	for k, t := range f.state.Tasks {
		copy.Tasks[k] = t
	}
	// The RPC read view does not need the replay cache. Snapshots always do.
	copy.Commands = nil
	copy.Events = append([]coord.Event(nil), f.state.Events...)
	return &copy
}
func (f *store) Snapshot() (raft.FSMSnapshot, error) {
	f.mu.RLock()
	defer f.mu.RUnlock()
	b, e := json.Marshal(f.state)
	return snapshot(b), e
}
func (f *store) Restore(src io.ReadCloser) error {
	defer src.Close()
	var s coord.State
	if err := json.NewDecoder(src).Decode(&s); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !reflect.DeepEqual(f.state.Config, s.Config) || s.Tasks == nil || s.Commands == nil {
		return errors.New("invalid M0 snapshot or incompatible group")
	}
	f.state = &s
	return nil
}

type snapshot []byte

func (s snapshot) Release() {}
func (s snapshot) Persist(to raft.SnapshotSink) error {
	if _, err := to.Write(s); err != nil {
		_ = to.Cancel()
		return err
	}
	return to.Close()
}

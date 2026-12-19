// Package orders is the synthetic M0 target. The only possible mutation is
// changing how one fixture totals three integers. No project paths or shell.
package orders

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/lab/m0/internal/coord"
	db "go.etcd.io/bbolt"
)

const (
	broken   = "skip-last"
	fixed    = "all-rows"
	Expected = 46
)

var bucket = []byte("fixtures")

type Evidence struct {
	Input      string `json:"input"`
	Checkpoint string `json:"checkpoint"`
	Change     string `json:"change"`
	Before     int    `json:"before"`
	After      int    `json:"after"`
	Cases      int    `json:"cases"`
}

func sum(rows []int, rule string) int {
	n := len(rows)
	if rule == broken && n > 0 {
		n--
	}
	v := 0
	for _, x := range rows[:n] {
		v += x
	}
	return v
}
func Rehearse() Evidence {
	cases := []struct {
		rows []int
		want int
	}{
		{nil, 0}, {[]int{4}, 4}, {[]int{22, 14, 10}, 46}, {[]int{7, -2}, 5}, {[]int{4, 6, 8, 12}, 30},
	}
	e := Evidence{Cases: len(cases), Input: inputVersion(broken, 1)}
	for _, tt := range cases {
		if sum(tt.rows, broken) == tt.want {
			e.Before++
		}
		if sum(tt.rows, fixed) == tt.want {
			e.After++
		}
	}
	e.Checkpoint = coord.Digest("reproduced", e.Input, "http=200", "actual=36", "expected=46")
	e.Change = coord.Digest("fixture.patch.v1", e.Input, fixed, fmt.Sprint(e.After))
	return e
}
func inputVersion(rule string, rev int) string {
	return coord.Digest("fixture.v1", rule, fmt.Sprint(rev))
}

type record struct {
	Rule    string
	Version int
	Count   int
	Effect  string
	Receipt string
}

func (r record) Input() string { return inputVersion(r.Rule, r.Version) }

type View struct {
	HTTP     int    `json:"http"`
	Total    int    `json:"total"`
	Expected int    `json:"expected"`
	Input    string `json:"input"`
	Writes   int    `json:"writes"`
	Receipt  string `json:"receipt,omitempty"`
	Effect   string `json:"effect,omitempty"`
}
type Target struct{ db *db.DB }

func Open(dir string) (*Target, error) {
	b, err := db.Open(filepath.Join(dir, "orders.db"), 0600, &db.Options{Timeout: time.Second})
	if err != nil {
		return nil, err
	}
	if err = b.Update(func(tx *db.Tx) error { _, e := tx.CreateBucketIfNotExists(bucket); return e }); err != nil {
		_ = b.Close()
		return nil, err
	}
	return &Target{b}, nil
}
func (t *Target) Close() error { return t.db.Close() }

func load(tx *db.Tx, id string) (record, error) {
	raw := tx.Bucket(bucket).Get([]byte(id))
	if raw == nil {
		return record{Rule: broken, Version: 1}, nil
	}
	var r record
	err := json.Unmarshal(raw, &r)
	return r, err
}
func save(tx *db.Tx, id string, r record) error {
	raw, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return tx.Bucket(bucket).Put([]byte(id), raw)
}

// Probe crosses a real ephemeral loopback HTTP endpoint. The inspection API
// neither accepts network destinations nor exposes a network write path.
func (t *Target) Probe(id string) (View, error) {
	var r record
	err := t.db.View(func(tx *db.Tx) error {
		var err error
		r, err = load(tx, id)
		return err
	})
	if err != nil {
		return View{}, err
	}
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" || req.URL.Path != "/receipts/smoke" {
			http.NotFound(w, req)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "ok", "total": sum([]int{22, 14, 10}, r.Rule)})
	}))
	defer api.Close()
	client := api.Client()
	client.Timeout = 2 * time.Second
	resp, err := client.Get(api.URL + "/receipts/smoke")
	if err != nil {
		return View{}, err
	}
	defer resp.Body.Close()
	var body struct {
		Total  int
		Status string
	}
	if err = json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return View{}, err
	}
	if body.Status != "ok" {
		return View{}, errors.New("unexpected fixture")
	}
	return View{resp.StatusCode, body.Total, Expected, r.Input(), r.Count, r.Receipt, r.Effect}, nil
}

// ExternalEdit changes the input revision without granting any write.
func (t *Target) ExternalEdit(id string) error {
	return t.db.Update(func(tx *db.Tx) error {
		r, e := load(tx, id)
		if e != nil {
			return e
		}
		r.Version++
		return save(tx, id, r)
	})
}

var ErrChanged = errors.New("input changed since review")
var ErrProof = errors.New("invalid approval or evidence")

// Publish may only be called by the target immediately after a successful,
// non-replayed claim. Actual publication and its receipt share one transaction.
func (t *Target) Publish(task coord.Task, group, device string) (string, error) {
	evidence := Rehearse()
	review := coord.Digest("review", group, task.ID, device, task.Input, task.Change, task.Checkpoint)
	if task.Phase != "claimed" || task.DecidedBy == "" || task.Destination != device ||
		task.Input != evidence.Input || task.Change != evidence.Change || task.Checkpoint != evidence.Checkpoint ||
		task.Review != review || task.Effect != coord.Digest("write", review) || evidence.After != evidence.Cases {
		return "", ErrProof
	}
	var receipt string
	err := t.db.Update(func(tx *db.Tx) error {
		r, e := load(tx, task.ID)
		if e != nil {
			return e
		}
		if r.Effect == task.Effect {
			receipt = r.Receipt
			return nil
		}
		if task.Input != r.Input() {
			return ErrChanged
		}
		r.Rule = fixed
		r.Version++
		r.Count++
		r.Effect = task.Effect
		r.Receipt = coord.Digest(task.ID, task.Effect, r.Input())
		receipt = r.Receipt
		return save(tx, task.ID, r)
	})
	return receipt, err
}

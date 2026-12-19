package orders

import (
	"errors"
	"sync"
	"testing"

	"github.com/Phuket4189/DeepSeek-SuperAgent/lab/m0/internal/coord"
)

func fixture() coord.Task {
	e := Rehearse()
	d := coord.Task{ID: "order", Phase: "claimed", Destination: "c", DecidedBy: "user", Input: e.Input, Change: e.Change, Checkpoint: e.Checkpoint}
	d.Review = coord.Digest("review", "g", d.ID, d.Destination, d.Input, d.Change, d.Checkpoint)
	d.Effect = coord.Digest("write", d.Review)
	return d
}

func TestOnePublicationDespiteRetries(t *testing.T) {
	dir := t.TempDir()
	r, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	before, err := r.Probe("order")
	evidence := Rehearse()
	if err != nil || before.HTTP != 200 || before.Total != 36 || evidence.Before != 1 || evidence.After != 5 || before.Writes != 0 {
		t.Fatal(before, evidence, err)
	}
	work := fixture()
	receipts := make(chan string, 12)
	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := r.Publish(work, "g", "c")
			if err != nil {
				t.Error(err)
				return
			}
			receipts <- v
		}()
	}
	wg.Wait()
	close(receipts)
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	after, err := restored.Probe(work.ID)
	if err != nil || after.Total != 46 || after.Writes != 1 || after.Receipt == "" {
		t.Fatal(after, err)
	}
	for v := range receipts {
		if v != after.Receipt {
			t.Fatal("different receipts for same change")
		}
	}
}
func TestNoStaleApprovalOrOverwritingUserEdits(t *testing.T) {
	r, err := Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	work := fixture()
	for _, adjust := range []func(*coord.Task){
		func(q *coord.Task) { q.Destination = "d" }, func(q *coord.Task) { q.Change = "other" },
		func(q *coord.Task) { q.Phase = "approved" }, func(q *coord.Task) { q.Review = "other" },
		func(q *coord.Task) { q.Checkpoint = "" }, func(q *coord.Task) { q.Effect = "other" },
	} {
		changed := work
		adjust(&changed)
		if _, err = r.Publish(changed, "g", "c"); !errors.Is(err, ErrProof) {
			t.Fatal("missing proof was accepted")
		}
	}
	if err = r.ExternalEdit(work.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Publish(work, "g", "c"); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	v, err := r.Probe(work.ID)
	if err != nil || v.Writes != 0 || v.Total != 36 {
		t.Fatal(v, err)
	}
}

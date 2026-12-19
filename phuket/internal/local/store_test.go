package local

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
)

func sample() task.Request {
	return task.Request{Nonce: "fixed-test", Name: "example.csv", Body: "n\n12\n34\n", Goal: "统计", Mode: "analyze"}
}

func TestDurableIdentityAndRevocation(t *testing.T) {
	home := filepath.Join(t.TempDir(), "private")
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	device := s.Device()
	if device == "" {
		t.Fatal("no device")
	}
	if second, e := Open(home); e == nil {
		second.Close()
		t.Fatal("second writer accepted")
	} else if !errors.Is(e, ErrBusy) {
		t.Fatal(e)
	}
	job, err := s.Create(sample(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	s, err = Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	other, err := s.Create(sample(), "")
	if err != nil || job.ID != other.ID || device != s.Device() {
		t.Fatal("identity changed", err)
	}
	r := sample()
	r.Body = "updated"
	if _, err = s.Create(r, ""); !errors.Is(err, ErrConflict) {
		t.Fatal("nonce reuse")
	}
	job.State = "paused"
	paused, err := s.Change(job, "paused")
	if err != nil {
		t.Fatal(err)
	}
	job.State = "revoked"
	if _, e := s.Change(job, "late"); !errors.Is(e, ErrConflict) {
		t.Fatal("late transition")
	}
	if x, err := s.Body(job.ID); err != nil || x != sample().Body {
		t.Fatal("revocation was not rolled back")
	}
	paused.State = "revoked"
	if _, err = s.Change(paused, "revoke"); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Body(job.ID); err == nil {
		t.Fatal("retained input")
	}
	events, err := s.Events(job.ID, 0)
	if err != nil || len(events) != 3 || events[2].State != "revoked" {
		t.Fatal(events, err)
	}
	rows, err := s.List()
	if err != nil || len(rows) != 1 || rows[0].State != "revoked" {
		t.Fatal(rows, err)
	}
}

func TestSafeDeliveryAndReadback(t *testing.T) {
	home := filepath.Join(t.TempDir(), "private")
	s, err := Open(home)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	job, err := s.Create(sample(), "")
	if err != nil {
		t.Fatal(err)
	}
	if err = job.Measure(sample().Body); err != nil {
		t.Fatal(err)
	}
	if err = job.Compose(""); err != nil {
		t.Fatal(err)
	}
	if _, err = s.Publish(job); !errors.Is(err, ErrConflict) {
		t.Fatal("unapproved")
	}
	job.State = "writing"
	job, err = s.Change(job, "approved")
	if err != nil {
		t.Fatal(err)
	}
	name, err := s.Publish(job)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Publish(job)
	if err != nil || name != second {
		t.Fatal("replay", err)
	}
	if _, _, err = s.Download(job.ID); err == nil {
		t.Fatal("not done")
	}
	job.Output, job.State = name, "done"
	job, err = s.Change(job, "ok")
	if err != nil {
		t.Fatal(err)
	}
	_, data, err := s.Download(job.ID)
	if err != nil || data != job.Draft {
		t.Fatal(err)
	}
	dir := filepath.Join(home, "outputs")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatal("duplicate delivery", err)
	}
	if err = os.WriteFile(filepath.Join(dir, name), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, e := s.Download(job.ID); !errors.Is(e, ErrChanged) {
		t.Fatal("file replacement accepted")
	}
}
func TestSymlinkRejected(t *testing.T) {
	parent := t.TempDir()
	real := filepath.Join(parent, "real")
	if e := os.Mkdir(real, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(parent, "linked")
	if e := os.Symlink(real, path); e != nil {
		t.Skip("symlink unsupported")
	}
	if s, e := Open(path); e == nil {
		s.Close()
		t.Fatal("opened symlink")
	}
}

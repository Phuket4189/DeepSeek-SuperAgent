package fleet

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/pair"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

var tools = []string{"analyze", "hash"}

func newIdentity(t *testing.T, label, addr string) *pair.Identity {
	t.Helper()
	d, err := pair.Create(filepath.Join(t.TempDir(), "设备"), label, addr, tools)
	if err != nil {
		t.Fatal(err)
	}
	return d
}
func openDevice(t *testing.T, id *pair.Identity) *Store {
	t.Helper()
	s, err := Open(id)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func coordinator(t *testing.T) *Store {
	t.Helper()
	return openDevice(t, newIdentity(t, "Mac", "127.0.0.1:42000"))
}
func enroll(t *testing.T, core *Store, label string, allowed []string) *Store {
	t.Helper()
	d := newIdentity(t, label, "")
	inv, err := core.Enroll(d.Card, d.Card.ID, allowed)
	if err != nil {
		t.Fatal(err)
	}
	if err = d.Join(inv, core.Identity.Card.ID); err != nil {
		t.Fatal(err)
	}
	return openDevice(t, d)
}
func capability(os string, grants []string) *wire.Capability {
	return &wire.Capability{Os: os, Arch: "amd64", Sampled: true, CpuPercent: 24, Cores: 8, AvailableMib: 1024, Tools: grants}
}
func beat(t *testing.T, core *Store, d *pair.Identity, c *wire.Capability) ([]*wire.Member, error) {
	t.Helper()
	var m []*wire.Member
	err := core.transact(func(tx *sql.Tx) error {
		var e error
		m, e = core.heartbeat(tx, d.Card.ID, d.Card.DER, &wire.Request{Grant: d.Membership.Grant, Capability: c}, core.now())
		return e
	})
	return m, err
}
func TestGrantChecksEveryHeartbeat(t *testing.T) {
	core := coordinator(t)
	worker := enroll(t, core, "Linux", []string{"hash"})
	d := worker.Identity
	if _, err := core.Enroll(d.Card, d.Card.ID, tools); err == nil {
		t.Fatal("second invitation")
	}
	if err := worker.Revoke(core.Identity.Card.ID, core.Identity.Membership.Grant); err == nil {
		t.Fatal("worker revoked core")
	}
	if m, err := beat(t, core, core.Identity, capability("darwin", tools)); err != nil || len(m) != 1 {
		t.Fatal("unclaimed received visibility", err)
	}
	if _, err := beat(t, core, d, capability("linux", tools)); !errors.Is(err, ErrDenied) {
		t.Fatal("overclaim", err)
	}
	good := capability("linux", d.Membership.Tools)
	if m, err := beat(t, core, d, good); err != nil || len(m) != 2 {
		t.Fatal(err, len(m))
	}
	if err := core.Revoke(d.Card.ID, task.ID()); !errors.Is(err, ErrStale) {
		t.Fatal("stale revoke")
	}
	if err := core.Revoke(d.Card.ID, d.Membership.Grant); err != nil {
		t.Fatal(err)
	}
	if _, err := beat(t, core, d, good); !errors.Is(err, ErrDenied) {
		t.Fatal("retained access")
	}
	if cards, err := core.Cards(); err != nil || len(cards) != 0 {
		t.Fatal("TLS allowlist retained device")
	}
	replacement, err := core.Enroll(d.Card, d.Card.ID, tools)
	if err != nil || replacement.Grant == d.Membership.Grant {
		t.Fatal("grant reused")
	}
	if _, err := beat(t, core, d, good); !errors.Is(err, ErrDenied) {
		t.Fatal("old enrollment revived", err)
	}
}
func TestExpiryAndDurableServiceLock(t *testing.T) {
	core := coordinator(t)
	worker := enroll(t, core, "Windows", tools)
	lock, err := worker.LockService()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := worker.LockService(); !errors.Is(err, ErrBusy) {
		t.Fatal("second service", err)
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	d := worker.Identity
	core.now = func() int64 { return d.Membership.ClaimBy + 1 }
	if _, err = beat(t, core, d, capability("windows", tools)); !errors.Is(err, ErrDenied) {
		t.Fatal("late claim", err)
	}
	d2, err := pair.Load(d.Home)
	if err != nil {
		t.Fatal(err)
	}
	d2.Membership.Grant = task.ID()
	if s, err := Open(d2); err == nil {
		s.Close()
		t.Fatal("wrong grant opened previous profile")
	}
}

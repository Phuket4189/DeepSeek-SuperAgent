// Package fleet persists an independent endpoint and, on the chosen device
// only, authoritative dispatch decisions. The legacy Hub is never contacted.
package fleet

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/gofrs/flock"
	"google.golang.org/protobuf/proto"
	_ "modernc.org/sqlite"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/pair"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/route"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

const (
	Heartbeat    = 2 * time.Second
	OfflineAfter = 12 * time.Second
	Lease        = 45 * time.Second
)

var (
	ErrDenied   = errors.New("设备未获授权、授权已过期或已撤销")
	ErrInvalid  = errors.New("无效的设备协议、用途或操作")
	ErrStale    = errors.New("任务或授权已经变更")
	ErrBusy     = errors.New("这个目录已有运行中的设备进程")
	ErrNoRoster = errors.New("尚未连接核心，等待第一次设备同步")
)

const schema = `
PRAGMA journal_mode=WAL;
CREATE TABLE IF NOT EXISTS profile(singleton INTEGER PRIMARY KEY CHECK(singleton=1),
    device TEXT NOT NULL, workspace TEXT NOT NULL, grant_id TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS peers(
    device TEXT PRIMARY KEY, grant_id TEXT UNIQUE NOT NULL, card BLOB NOT NULL,
    invitation BLOB NOT NULL, claimed INTEGER NOT NULL, revoked INTEGER NOT NULL DEFAULT 0,
    seen INTEGER NOT NULL DEFAULT 0, capability BLOB
);
CREATE TABLE IF NOT EXISTS receipts(device TEXT NOT NULL,grant_id TEXT NOT NULL,
    command TEXT NOT NULL, fingerprint TEXT NOT NULL, rejection TEXT NOT NULL,
    PRIMARY KEY(device,grant_id,command));
CREATE TABLE IF NOT EXISTS events(
    seq INTEGER PRIMARY KEY AUTOINCREMENT, task TEXT NOT NULL, revision INTEGER NOT NULL,
    state TEXT NOT NULL, note TEXT NOT NULL, at_ms INTEGER NOT NULL, UNIQUE(task,revision));
CREATE TABLE IF NOT EXISTS jobs(task TEXT PRIMARY KEY, input BLOB NOT NULL,
    view BLOB NOT NULL, seq INTEGER UNIQUE NOT NULL, state TEXT NOT NULL, executor TEXT NOT NULL,
    lease INTEGER NOT NULL, checked INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS ready ON jobs(state,checked,seq);
CREATE UNIQUE INDEX IF NOT EXISTS single_assignment ON jobs(executor)
  WHERE state IN ('offered','running');
CREATE TABLE IF NOT EXISTS audience(task TEXT NOT NULL REFERENCES jobs(task),
    device TEXT NOT NULL, grant_id TEXT NOT NULL, PRIMARY KEY(task,device));
CREATE INDEX IF NOT EXISTS visible ON audience(device,grant_id,task);
CREATE TABLE IF NOT EXISTS last_sync(singleton INTEGER PRIMARY KEY CHECK(singleton=1),
    offset INTEGER NOT NULL, seen INTEGER NOT NULL, roster BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS feed(task TEXT PRIMARY KEY, seq INTEGER UNIQUE NOT NULL,view BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS outbox(
    seq INTEGER PRIMARY KEY AUTOINCREMENT, command TEXT NOT NULL UNIQUE, task TEXT NOT NULL,
    kind TEXT NOT NULL, digest TEXT NOT NULL, packet BLOB, note TEXT NOT NULL DEFAULT '',
    created INTEGER NOT NULL, ack INTEGER NOT NULL DEFAULT 0);
CREATE INDEX IF NOT EXISTS sending ON outbox(ack,seq);
CREATE TABLE IF NOT EXISTS accepted(
    attempt TEXT PRIMARY KEY, task TEXT NOT NULL, device TEXT NOT NULL, grant_id TEXT NOT NULL,
    tool TEXT NOT NULL, confirmed INTEGER NOT NULL DEFAULT 0, finished INTEGER NOT NULL DEFAULT 0);
PRAGMA user_version=1;
`

type Store struct {
	Identity *pair.Identity
	db       *sql.DB
	now      func() int64
}

func Open(id *pair.Identity) (*Store, error) {
	if id == nil || !id.Allowed() {
		return nil, ErrDenied
	}
	path := filepath.Join(id.Home, "mesh.sqlite")
	for _, file := range []string{path, path + "-shm", path + "-wal", path + "-journal", filepath.Join(id.Home, "mesh.lock")} {
		info, err := os.Lstat(file)
		if err == nil && !info.Mode().IsRegular() {
			return nil, ErrInvalid
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	}
	path = filepath.ToSlash(path)
	if runtime.GOOS == "windows" {
		path = "/" + path
	}
	uri := url.URL{Scheme: "file", Path: path}
	q := uri.Query()
	for _, p := range []string{"foreign_keys(1)", "busy_timeout(5000)", "synchronous(FULL)"} {
		q.Add("_pragma", p)
	}
	q.Set("_txlock", "immediate")
	uri.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	ok := false
	defer func() {
		if !ok {
			db.Close()
		}
	}()
	var version int
	if err = db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return nil, err
	}
	if version > 1 {
		return nil, errors.New("设备数据来自更高版本")
	}
	if _, err = db.Exec(schema); err != nil {
		return nil, err
	}
	s := &Store{Identity: id, db: db, now: task.Now}
	m := id.Membership
	err = s.transact(func(tx *sql.Tx) error {
		if _, err := tx.Exec("INSERT OR IGNORE INTO profile VALUES(1,?,?,?)", id.Card.ID, m.Workspace, m.Grant); err != nil {
			return err
		}
		var match int
		if err := tx.QueryRow("SELECT count(*) FROM profile WHERE device=? AND workspace=? AND grant_id=?", id.Card.ID, m.Workspace, m.Grant).Scan(&match); err != nil {
			return err
		}
		if match != 1 {
			return ErrDenied
		}
		if id.IsCore() {
			_, err := tx.Exec("INSERT OR IGNORE INTO peers(device,grant_id,card,invitation,claimed) VALUES(?,?,?,?,1)", id.Card.ID, m.Grant, asJSON(id.Card), asJSON(m))
			return err
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	ok = true
	return s, nil
}
func (s *Store) LockService() (*flock.Flock, error) {
	l := flock.New(filepath.Join(s.Identity.Home, "mesh.lock"))
	ok, err := l.TryLock()
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrBusy
	}
	return l, nil
}
func (s *Store) Close() error { return s.db.Close() }
func (s *Store) transact(fn func(*sql.Tx) error) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err = fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
func asJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic("invariant: primitive enrollment encoding")
	}
	return b
}
func pack(m proto.Message) []byte {
	b, err := (proto.MarshalOptions{Deterministic: true}).Marshal(m)
	if err != nil {
		panic("invariant: validated wire message")
	}
	return b
}

type registration struct {
	card    pair.Card
	inv     pair.Invitation
	claimed bool
	seen    int64
	caps    *wire.Capability
}

func (p registration) live(now int64) bool {
	return p.inv.Until > now && (p.claimed || p.inv.ClaimBy > now)
}
func (p registration) member(now int64) *wire.Member {
	return &wire.Member{Audience: &wire.Audience{Device: p.card.ID, Grant: p.inv.Grant},
		Label: p.card.Label, Capability: p.caps, SeenMs: p.seen, Core: p.inv.Core.ID == p.card.ID,
		Online: p.seen > 0 && p.seen <= now && now-p.seen < OfflineAfter.Milliseconds()}
}
func (s *Store) roster(tx *sql.Tx, now int64) ([]registration, error) {
	rows, err := tx.Query("SELECT card,invitation,claimed,seen,capability FROM peers WHERE revoked=0 ORDER BY device")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var members []registration
	for rows.Next() {
		var c, v, cap []byte
		var reg registration
		if err = rows.Scan(&c, &v, &reg.claimed, &reg.seen, &cap); err != nil {
			return nil, err
		}
		if json.Unmarshal(c, &reg.card) != nil || json.Unmarshal(v, &reg.inv) != nil {
			return nil, ErrInvalid
		}
		if !reg.live(now) {
			continue
		}
		if reg.inv.Workspace != s.Identity.Membership.Workspace || reg.inv.Verify(reg.card, s.Identity.Card.ID, false) != nil {
			return nil, ErrDenied
		}
		if len(cap) > 0 {
			reg.caps = new(wire.Capability)
			if proto.Unmarshal(cap, reg.caps) != nil || !route.Valid(reg.caps, reg.inv.Tools) {
				return nil, ErrInvalid
			}
		}
		members = append(members, reg)
	}
	return members, rows.Err()
}

// Enroll is local-operator-only. Pending devices cannot receive any views
// until they possess their own key and actually redeem the grant.
func (s *Store) Enroll(card pair.Card, pin string, tools []string) (pair.Invitation, error) {
	inv, err := s.Identity.Issue(card, pin, tools)
	if err != nil {
		return pair.Invitation{}, err
	}
	err = s.transact(func(tx *sql.Tx) error {
		roster, err := s.roster(tx, s.now())
		if err != nil {
			return err
		}
		if len(roster) >= wire.MaxMembers {
			return errors.New("设备组已满")
		}
		for _, member := range roster {
			if member.card.ID == card.ID {
				return errors.New("设备已获授权，请勿重复登记")
			}
		}
		_, err = tx.Exec(`INSERT INTO peers(device,grant_id,card,invitation,claimed) VALUES(?,?,?,?,0)
            ON CONFLICT(device) DO UPDATE SET grant_id=excluded.grant_id,card=excluded.card,
            invitation=excluded.invitation,claimed=0,revoked=0,seen=0,capability=NULL`, card.ID, inv.Grant, asJSON(card), asJSON(inv))
		return err
	})
	if err != nil {
		return pair.Invitation{}, err
	}
	return inv, nil
}
func (s *Store) Revoke(device, grant string) error {
	if !s.Identity.IsCore() || device == s.Identity.Card.ID || !s.Identity.Allowed() {
		return ErrDenied
	}
	return s.transact(func(tx *sql.Tx) error {
		r, err := tx.Exec("UPDATE peers SET revoked=1,seen=0 WHERE device=? AND grant_id=? AND revoked=0", device, grant)
		if err != nil {
			return err
		}
		if n, e := r.RowsAffected(); e != nil || n != 1 {
			return ErrStale
		}
		// Force a lease check on the next heartbeat. Only read-only tasks
		// are eligible for reassignment in this trial.
		_, err = tx.Exec("UPDATE jobs SET lease=0 WHERE executor=? AND state IN ('offered','running')", device)
		return err
	})
}
func (s *Store) Cards() ([]pair.Card, error) {
	if !s.Identity.IsCore() {
		return nil, ErrDenied
	}
	var cards []pair.Card
	err := s.transact(func(tx *sql.Tx) error {
		r, err := s.roster(tx, s.now())
		if err != nil {
			return err
		}
		for _, m := range r {
			if m.card.ID != s.Identity.Card.ID {
				cards = append(cards, m.card)
			}
		}
		return nil
	})
	return cards, err
}

func (s *Store) heartbeat(tx *sql.Tx, peerID string, der []byte, req *wire.Request, now int64) ([]*wire.Member, error) {
	roster, err := s.roster(tx, now)
	if err != nil {
		return nil, err
	}
	var members []*wire.Member
	found := false
	for _, m := range roster {
		if m.card.ID == peerID {
			if !bytes.Equal(der, m.card.DER) || req.Grant != m.inv.Grant || !route.Valid(req.Capability, m.inv.Tools) {
				return nil, ErrDenied
			}
			m.claimed, m.seen, m.caps = true, now, req.Capability
			if _, err = tx.Exec("UPDATE peers SET claimed=1,seen=?,capability=? WHERE device=? AND grant_id=?", now, pack(m.caps), peerID, req.Grant); err != nil {
				return nil, err
			}
			found = true
		}
		if m.claimed {
			members = append(members, m.member(now))
		}
	}
	if !found {
		return nil, ErrDenied
	}
	return members, nil
}

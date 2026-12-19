package fleet

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/route"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

// Outbox rows survive shutdown. Acknowledgement removes the payload, retaining
// its identity so reusing the command can never silently widen the audience.
func enqueue(tx *sql.Tx, req *wire.Request, id, kind string, now int64) error {
	if !identifier.MatchString(req.Command) || !wire.Known(req) {
		return ErrInvalid
	}
	hash := fingerprint(req)
	_, err := tx.Exec(`INSERT OR IGNORE INTO outbox(command,task,kind,digest,packet,created)
        VALUES(?,?,?,?,?,?)`, req.Command, id, kind, hash, pack(req), now)
	if err != nil {
		return err
	}
	var previous string
	if err = tx.QueryRow("SELECT digest FROM outbox WHERE command=?", req.Command).Scan(&previous); err != nil {
		return err
	}
	if previous != hash {
		return ErrStale
	}
	return nil
}
func last(tx *sql.Tx) (*wire.Response, int64, error) {
	r := new(wire.Response)
	var raw []byte
	var seen int64
	err := tx.QueryRow("SELECT roster,seen FROM last_sync WHERE singleton=1").Scan(&raw, &seen)
	if errors.Is(err, sql.ErrNoRows) {
		return r, 0, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if proto.Unmarshal(raw, r) != nil || !wire.Known(r) {
		return nil, 0, ErrInvalid
	}
	return r, seen, nil
}

// Submit freezes the last locally observed grants, even when disconnected.
// UI callers supply exactly the set they displayed. A CLI can opt into the
// entire current group by passing nil. An explicit empty list is invalid.
func (s *Store) Submit(id string, in *wire.Input, paused bool, audience []*wire.Audience) (string, error) {
	if !s.Identity.Allowed() {
		return "", ErrDenied
	}
	if err := route.Validate(in); err != nil {
		return "", err
	}
	if id == "" {
		id = task.ID()
	}
	if !identifier.MatchString(id) {
		return "", ErrInvalid
	}
	err := s.transact(func(tx *sql.Tx) error {
		snapshot, _, err := last(tx)
		if err != nil {
			return err
		}
		if len(snapshot.Members) == 0 {
			return ErrNoRoster
		}
		if audience == nil {
			for _, member := range snapshot.Members {
				audience = append(audience, member.Audience)
			}
		} else {
			audience = slices.Clone(audience)
		}
		if len(audience) == 0 || len(audience) > wire.MaxMembers {
			return ErrInvalid
		}
		grants := map[string]string{}
		for _, a := range audience {
			if a == nil || a.Device == "" || a.Grant == "" || grants[a.Device] != "" ||
				!slices.ContainsFunc(snapshot.Members, func(m *wire.Member) bool { return proto.Equal(a, m.Audience) }) {
				return ErrStale
			}
			grants[a.Device] = a.Grant
		}
		if grants[s.Identity.Card.ID] != s.Identity.Membership.Grant || grants[s.Identity.Membership.Core.ID] == "" {
			return ErrDenied
		}
		slices.SortFunc(audience, func(a, b *wire.Audience) int { return strings.Compare(a.Device, b.Device) })
		req := &wire.Request{Command: id, Operation: &wire.Request_Submit{Submit: &wire.Submit{
			Task: id, Input: in, Paused: paused, Audience: audience}}}
		return enqueue(tx, req, id, "submit", s.now())
	})
	return id, err
}
func (s *Store) Control(id string, revision uint64, action string) (string, error) {
	if !s.Identity.Allowed() {
		return "", ErrDenied
	}
	if !identifier.MatchString(id) || revision == 0 || !slices.Contains([]string{"pause", "resume", "cancel"}, action) {
		return "", ErrInvalid
	}
	command := task.SHA(fmt.Sprintf("control/%s/%d/%s", id, revision, action))[:32]
	err := s.transact(func(tx *sql.Tx) error {
		v, err := view(tx, id)
		if err != nil {
			return err
		}
		if v.Origin != s.Identity.Card.ID {
			return ErrDenied
		}
		if v.Revision != revision || !active(v.State) {
			return ErrStale
		}
		r := &wire.Request{Command: command, Operation: &wire.Request_Control{Control: &wire.Control{Task: id, Action: action, ExpectedRevision: revision}}}
		return enqueue(tx, r, id, action, s.now())
	})
	return command, err
}

// Next chooses the oldest pending operation, prioritizing revocation of
// active jobs, offers and results over new submissions.
func (s *Store) Next(c *wire.Capability) (*wire.Request, error) {
	me := s.Identity
	if !me.Allowed() || !route.Valid(c, me.Membership.Tools) {
		return nil, ErrDenied
	}
	req := new(wire.Request)
	err := s.transact(func(tx *sql.Tx) error {
		var body []byte
		err := tx.QueryRow(`SELECT packet FROM outbox WHERE ack=0
            ORDER BY CASE kind WHEN 'cancel' THEN 0 WHEN 'pause' THEN 0 WHEN 'finish' THEN 1
              WHEN 'accept' THEN 1 ELSE 2 END, seq LIMIT 1`).Scan(&body)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if len(body) > 0 && proto.Unmarshal(body, req) != nil {
			return ErrInvalid
		}
		req.Major, req.Workspace, req.Core, req.Grant, req.Capability = wire.Major, me.Membership.Workspace, me.Membership.Core.ID, me.Membership.Grant, c
		err = tx.QueryRow("SELECT offset FROM last_sync WHERE singleton=1").Scan(&req.After)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if !wire.Known(req) {
			return ErrInvalid
		}
		return nil
	})
	return req, err
}
func view(tx *sql.Tx, id string) (*wire.View, error) {
	var b []byte
	if err := tx.QueryRow("SELECT view FROM feed WHERE task=?", id).Scan(&b); err != nil {
		return nil, err
	}
	v := new(wire.View)
	if proto.Unmarshal(b, v) != nil || !wire.Known(v) || v.Task != id {
		return nil, ErrInvalid
	}
	return v, nil
}
func (s *Store) View(id string) (*wire.View, error) {
	if !identifier.MatchString(id) {
		return nil, ErrInvalid
	}
	var v *wire.View
	err := s.transact(func(tx *sql.Tx) error {
		var err error
		v, err = view(tx, id)
		return err
	})
	if v != nil && v.State == "ready" && (v.Report == "" || v.Digest != task.SHA(v.Report)) {
		return nil, ErrInvalid
	}
	return v, err
}
func applyView(tx *sql.Tx, r *wire.Response) error {
	v := r.View
	if v == nil {
		return nil
	}
	if !identifier.MatchString(v.Task) || v.Revision == 0 || len(v.History) == 0 || len(v.History) > 32 || v.History[len(v.History)-1].Revision != v.Revision ||
		!task.ValidFile(v.Filename) || len(v.Report) > 80<<10 || v.Size > wire.InputLimit || v.State == "ready" && (v.Report == "" || v.Digest != task.SHA(v.Report)) ||
		v.State != "ready" && (v.Report != "" || v.Digest != "") {
		return ErrInvalid
	}
	old, err := view(tx, v.Task)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if old != nil && (old.Revision >= v.Revision || old.InputSha256 != v.InputSha256 || old.Origin != v.Origin) {
		return ErrStale
	}
	_, err = tx.Exec(`INSERT INTO feed(task,seq,view) VALUES(?,?,?)
        ON CONFLICT(task) DO UPDATE SET seq=excluded.seq,view=excluded.view`, v.Task, r.Cursor, pack(v))
	return err
}

func processAck(tx *sql.Tx, req *wire.Request, r *wire.Response, now int64) error {
	if r.Acknowledged == "" {
		return nil
	}
	done, err := tx.Exec("UPDATE outbox SET packet=NULL,ack=?,note=? WHERE command=? AND digest=? AND ack=0", now, r.Rejection, r.Acknowledged, fingerprint(req))
	if err != nil {
		return err
	}
	if n, err := done.RowsAffected(); err != nil || n != 1 {
		return ErrStale
	}
	if a := req.GetAccept(); a != nil && r.Rejection == "" {
		_, err = tx.Exec("UPDATE accepted SET confirmed=1 WHERE attempt=? AND task=? AND grant_id=?", a.Attempt, a.Task, a.Grant)
	}
	return err
}
func (s *Store) receiveWork(tx *sql.Tx, r *wire.Response) (bool, error) {
	w := r.Work
	if w == nil {
		return false, nil
	}
	a := w.Assignment
	if a == nil || a.Executor != s.Identity.Card.ID || a.Grant != s.Identity.Membership.Grant || a.CoreEpoch != wire.FixedEpoch ||
		!identifier.MatchString(a.Task) || !identifier.MatchString(a.Attempt) || !slices.Contains(s.Identity.Membership.Tools, w.Tool) ||
		w.LeaseUntilMs <= r.NowMs || w.LeaseUntilMs > r.NowMs+Lease.Milliseconds() {
		return false, ErrDenied
	}
	if w.Input == nil {
		_, err := tx.Exec(`INSERT OR IGNORE INTO accepted(attempt,task,device,grant_id,tool)
            VALUES(?,?,?,?,?)`, a.Attempt, a.Task, a.Executor, a.Grant, w.Tool)
		if err != nil {
			return false, err
		}
		req := &wire.Request{Command: task.SHA("accept/" + a.Attempt)[:32], Operation: &wire.Request_Accept{Accept: a}}
		return false, enqueue(tx, req, a.Task, "accept", s.now())
	}
	// The body can only be used after our own durable acceptance was acked.
	var finished bool
	err := tx.QueryRow(`SELECT finished FROM accepted WHERE attempt=? AND task=? AND device=?
        AND grant_id=? AND tool=? AND confirmed=1`, a.Attempt, a.Task, a.Executor, a.Grant, w.Tool).Scan(&finished)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrDenied
	}
	return !finished, err
}

// Apply accepts only a response matching this device, membership and cursor.
// The outbox ack, latest view, new cursor and accepted work commit atomically.
// Deterministic computation can be recovered by asking for the same live lease.
func (s *Store) Apply(req *wire.Request, r *wire.Response, elapsed time.Duration) (bool, error) {
	me := s.Identity
	if !me.Allowed() || req == nil || r == nil || r.Major != wire.Major || !wire.Known(r) || r.Workspace != me.Membership.Workspace ||
		r.Core != me.Membership.Core.ID || r.Grant != me.Membership.Grant || r.Acknowledged != req.Command ||
		len(r.Members) > wire.MaxMembers || r.Cursor < req.After || (r.View == nil) != (r.Cursor == req.After) ||
		!slices.ContainsFunc(r.Members, func(m *wire.Member) bool {
			return m.GetAudience().GetDevice() == me.Card.ID && m.Audience.Grant == r.Grant
		}) {
		return false, ErrInvalid
	}
	run := false
	err := s.transact(func(tx *sql.Tx) error {
		previous, _, err := last(tx)
		if err != nil {
			return err
		}
		if previous.Cursor != req.After {
			return ErrStale
		}
		if err = applyView(tx, r); err != nil {
			return err
		}
		if err = processAck(tx, req, r, s.now()); err != nil {
			return err
		}
		if r.Work != nil && elapsed.Milliseconds() < r.Work.LeaseUntilMs-r.NowMs {
			if run, err = s.receiveWork(tx, r); err != nil {
				return err
			}
		}
		cache := &wire.Response{Major: r.Major, Workspace: r.Workspace, Core: r.Core, Grant: r.Grant, NowMs: r.NowMs, Members: r.Members, Cursor: r.Cursor}
		_, err = tx.Exec("INSERT OR REPLACE INTO last_sync VALUES(1,?,?,?)", r.Cursor, s.now(), pack(cache))
		return err
	})
	if err != nil {
		return false, err
	}
	if run {
		result := route.Finish(r.Work, req.Capability)
		a := r.Work.Assignment
		finish := &wire.Request{Command: task.SHA("finish/" + a.Attempt)[:32], Operation: &wire.Request_Finish{Finish: result}}
		err = s.transact(func(tx *sql.Tx) error {
			if err := enqueue(tx, finish, a.Task, "finish", s.now()); err != nil {
				return err
			}
			_, err := tx.Exec("UPDATE accepted SET finished=1 WHERE attempt=?", a.Attempt)
			return err
		})
	}
	return r.View != nil || req.Operation != nil || r.Work != nil, err
}

package fleet

import (
	"database/sql"
	"errors"
	"math"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/route"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
	"google.golang.org/protobuf/proto"
)

func ids(tx *sql.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
func revokeJobs(tx *sql.Tx, now int64, device, grant string) error {
	tasks, err := ids(tx, `SELECT a.task FROM audience a JOIN jobs j USING(task)
        WHERE a.device=? AND a.grant_id=? AND j.state IN ('offered','running','queued','waiting','paused')`, device, grant)
	if err != nil {
		return err
	}
	for _, id := range tasks {
		j, err := loadJob(tx, id)
		if err != nil {
			return err
		}
		switch {
		case j.view.Origin == device:
			err = j.record(tx, now, "cancelled", "发起端已被移出设备组，停止处理")
		case j.view.Executor == device:
			err = j.record(tx, now, "queued", "执行授权已撤销，撤回旧派工")
		}
		if err != nil {
			return err
		}
	}
	return nil
}
func schedule(tx *sql.Tx, now int64, members []*wire.Member) error {
	// A clock jump backward should not extend any outstanding permission.
	expired, err := ids(tx, `SELECT task FROM jobs WHERE state IN ('offered','running')
        AND (lease<=? OR lease>?)`, now, now+Lease.Milliseconds())
	if err != nil {
		return err
	}
	for _, id := range expired {
		j, err := loadJob(tx, id)
		if err != nil {
			return err
		}
		if err = j.record(tx, now, "queued", "原派工已到期，只读步骤可重新分配"); err != nil {
			return err
		}
	}
	busy, err := ids(tx, "SELECT executor FROM jobs WHERE state IN ('offered','running')")
	if err != nil {
		return err
	}
	byID := map[string]*wire.Member{}
	for _, m := range members {
		byID[m.Audience.Device] = m
	}
	for _, device := range busy {
		if m := byID[device]; m != nil {
			m.Busy = true
		}
	}
	// Rotate scans so incompatible older jobs do not block newer work.
	pending, err := ids(tx, `SELECT task FROM jobs WHERE state IN ('queued','waiting')
        ORDER BY checked,seq LIMIT 32`)
	if err != nil {
		return err
	}
	for _, id := range pending {
		j, err := loadJob(tx, id)
		if err != nil {
			return err
		}
		v := j.view
		var choices []*wire.Member
		for _, m := range members {
			if j.inScope(m.Audience.Device, m.Audience.Grant) {
				choices = append(choices, m)
			}
		}
		chosen, why := route.Rank(choices, v.Origin, j.input)
		v.Candidates = why
		if _, err = tx.Exec("UPDATE jobs SET checked=? WHERE task=?", now, id); err != nil {
			return err
		}
		if chosen == "" {
			// Avoid generating a new event on every heartbeat.
			if v.State != "waiting" {
				if err = j.record(tx, now, "waiting", "范围内暂时没有符合要求的执行端"); err != nil {
					return err
				}
			}
			continue
		}
		m := byID[chosen]
		v.Executor, v.Attempt, v.LeaseUntilMs = chosen, task.ID(), now+Lease.Milliseconds()
		m.Busy = true
		if err = j.record(tx, now, "offered", "已派给 "+m.Label+"，等待接单"); err != nil {
			return err
		}
	}
	return nil
}

func nextView(tx *sql.Tx, device, grant string, cursor uint64, r *wire.Response) error {
	var b []byte
	err := tx.QueryRow(`SELECT j.seq,j.view FROM audience a JOIN jobs j USING(task)
        WHERE a.device=? AND a.grant_id=? AND j.seq>? ORDER BY j.seq LIMIT 1`, device, grant, cursor).Scan(&r.Cursor, &b)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	r.View = new(wire.View)
	return proto.Unmarshal(b, r.View)
}
func nextWork(tx *sql.Tx, device, grant string, r *wire.Response) error {
	var id string
	err := tx.QueryRow("SELECT task FROM jobs WHERE executor=? AND state IN ('offered','running')", device).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	j, err := loadJob(tx, id)
	if err != nil {
		return err
	}
	if !j.inScope(device, grant) {
		return ErrDenied
	}
	r.Work = &wire.Work{Assignment: j.assignment(), Tool: j.view.Tool, LeaseUntilMs: j.view.LeaseUntilMs}
	if j.view.State == "running" {
		r.Work.Input = j.input
	}
	return nil
}

// Exchange is entered by an authenticated gRPC peer or the coordinator's
// own endpoint. Never take caller identity from protobuf fields.
func (s *Store) Exchange(who string, der []byte, req *wire.Request) (*wire.Response, error) {
	me := s.Identity
	if !me.IsCore() || !me.Allowed() {
		return nil, ErrDenied
	}
	if req == nil || req.Major != wire.Major || req.Workspace != me.Membership.Workspace || req.Core != me.Card.ID ||
		req.After > math.MaxInt64 || req.Operation == nil && req.Command != "" ||
		req.Operation != nil && !identifier.MatchString(req.Command) || !wire.Known(req) {
		return nil, ErrInvalid
	}
	r := &wire.Response{Major: wire.Major, Workspace: req.Workspace, Core: req.Core,
		Grant: req.Grant, Acknowledged: req.Command, Cursor: req.After}
	err := s.transact(func(tx *sql.Tx) error {
		now := s.now()
		r.NowMs = now
		members, err := s.heartbeat(tx, who, der, req, now)
		if err != nil {
			return err
		}
		r.Members = members
		if r.Rejection, err = s.command(tx, now, who, members, req); err != nil {
			return err
		}
		if err = schedule(tx, now, members); err != nil {
			return err
		}
		if err = nextWork(tx, who, req.Grant, r); err != nil {
			return err
		}
		if err = nextView(tx, who, req.Grant, req.After, r); err != nil {
			return err
		}
		if proto.Size(r) > wire.FrameLimit && r.Work != nil {
			r.View = nil
			r.Cursor = req.After
		}
		if !wire.Known(r) {
			return ErrInvalid
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return r, nil
}

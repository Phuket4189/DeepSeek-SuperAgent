package fleet

import (
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/proto"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/route"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

var identifier = regexp.MustCompile(`^[0-9a-f]{32}$`)

type job struct {
	view  *wire.View
	input *wire.Input
	scope map[string]string
}

func loadJob(tx *sql.Tx, id string) (*job, error) {
	var v, b []byte
	if err := tx.QueryRow("SELECT view,input FROM jobs WHERE task=?", id).Scan(&v, &b); err != nil {
		return nil, err
	}
	j := &job{new(wire.View), new(wire.Input), map[string]string{}}
	if proto.Unmarshal(v, j.view) != nil || proto.Unmarshal(b, j.input) != nil || j.view.Task != id {
		return nil, ErrInvalid
	}
	rows, err := tx.Query("SELECT device,grant_id FROM audience WHERE task=?", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var device, grant string
		if err = rows.Scan(&device, &grant); err != nil {
			return nil, err
		}
		j.scope[device] = grant
	}
	return j, rows.Err()
}
func (j *job) record(tx *sql.Tx, now int64, state, note string) error {
	v := j.view
	v.State, v.Revision, v.UpdatedMs = state, v.Revision+1, now
	switch state {
	case "ready", "failed", "cancelled":
		j.input.Body = nil
		v.LeaseUntilMs = 0
	case "queued", "paused", "waiting":
		v.Executor, v.Attempt, v.LeaseUntilMs = "", "", 0
	}
	// The append-only event log remains complete. Bound the timeline attached
	// to an individual network update, independent of reconnect count.
	v.History = append(v.History, &wire.History{AtMs: now, Revision: v.Revision, State: state, Note: note})
	if len(v.History) > 32 {
		v.History = v.History[len(v.History)-32:]
	}
	r, err := tx.Exec("INSERT INTO events(task,revision,state,note,at_ms) VALUES(?,?,?,?,?)", v.Task, v.Revision, state, note, now)
	if err != nil {
		return err
	}
	seq, err := r.LastInsertId()
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO jobs(task,input,view,seq,state,executor,lease) VALUES(?,?,?,?,?,?,?)
        ON CONFLICT(task) DO UPDATE SET input=excluded.input,view=excluded.view,seq=excluded.seq,
        state=excluded.state,executor=excluded.executor,lease=excluded.lease`,
		v.Task, pack(j.input), pack(v), seq, state, v.Executor, v.LeaseUntilMs)
	if err != nil {
		return err
	}
	if v.Revision == 1 {
		for id, grant := range j.scope {
			if _, err = tx.Exec("INSERT INTO audience VALUES(?,?,?)", v.Task, id, grant); err != nil {
				return err
			}
		}
	}
	return nil
}
func (j *job) inScope(who, grant string) bool { return grant != "" && j.scope[who] == grant }
func (j *job) assignment() *wire.Attempt {
	v := j.view
	return &wire.Attempt{Task: v.Task, Attempt: v.Attempt, Executor: v.Executor, Grant: j.scope[v.Executor], CoreEpoch: wire.FixedEpoch}
}
func (j *job) ownsAttempt(id, grant string, a *wire.Attempt, now int64) bool {
	return j.inScope(id, grant) && j.view.Executor == id && j.view.LeaseUntilMs > now &&
		j.view.LeaseUntilMs <= now+Lease.Milliseconds() && proto.Equal(j.assignment(), a)
}

func submit(tx *sql.Tx, now int64, who, core string, members []*wire.Member, s *wire.Submit) (string, error) {
	if s == nil || !identifier.MatchString(s.Task) || route.Validate(s.Input) != nil || len(s.Audience) == 0 || len(s.Audience) > wire.MaxMembers {
		return "输入或任务范围无效", nil
	}
	scope := map[string]string{}
	for _, a := range s.Audience {
		if a == nil || a.Grant == "" || scope[a.Device] != "" || !slices.ContainsFunc(members, func(m *wire.Member) bool { return proto.Equal(a, m.Audience) }) {
			return "接收设备授权已变化，请重新选择", nil
		}
		scope[a.Device] = a.Grant
	}
	if scope[who] == "" || scope[core] == "" {
		return "范围必须包含发起端和核心", nil
	}
	var present int
	if err := tx.QueryRow("SELECT count(*) FROM jobs WHERE task=?", s.Task).Scan(&present); err != nil {
		return "", err
	}
	if present != 0 {
		return "请使用新的任务编号", nil
	}
	in := s.Input
	v := &wire.View{Task: s.Task, Origin: who, Goal: strings.TrimSpace(in.Goal), Filename: in.Filename, Tool: in.Tool,
		TargetOs: in.TargetOs, InputSha256: in.Sha256, Size: uint64(len(in.Body)), CreatedMs: now, PreferOther: in.PreferOther}
	j := job{v, in, scope}
	if s.Paused {
		return "", j.record(tx, now, "paused", "核心已受理，按要求暂停")
	}
	return "", j.record(tx, now, "queued", "核心已受理，设备范围已固定")
}
func active(state string) bool {
	return slices.Contains([]string{"queued", "waiting", "offered", "running", "paused"}, state)
}
func control(tx *sql.Tx, now int64, who, grant string, c *wire.Control) (string, error) {
	const denied = "无权操作、任务已更新或操作不适用"
	if c == nil || !identifier.MatchString(c.Task) {
		return denied, nil
	}
	j, err := loadJob(tx, c.Task)
	if errors.Is(err, sql.ErrNoRows) {
		return denied, nil
	}
	if err != nil {
		return "", err
	}
	v := j.view
	if who != v.Origin || !j.inScope(who, grant) || v.Revision != c.ExpectedRevision || !active(v.State) {
		return denied, nil
	}
	switch {
	case c.Action == "cancel":
		return "", j.record(tx, now, "cancelled", "发起端已取消，旧尝试不能提交")
	case c.Action == "pause" && v.State != "paused":
		return "", j.record(tx, now, "paused", "发起端已暂停，撤回在途尝试")
	case c.Action == "resume" && v.State == "paused":
		return "", j.record(tx, now, "queued", "发起端已恢复任务")
	}
	return denied, nil
}

func advance(tx *sql.Tx, now int64, who, grant string, a *wire.Attempt, f *wire.Finish) (string, error) {
	const stale = "这次派工已过期或不属于当前设备"
	if a == nil || !identifier.MatchString(a.Task) {
		return stale, nil
	}
	j, err := loadJob(tx, a.Task)
	if errors.Is(err, sql.ErrNoRows) {
		return stale, nil
	}
	if err != nil {
		return "", err
	}
	v := j.view
	if !j.ownsAttempt(who, grant, a, now) {
		return stale, nil
	}
	if f == nil {
		if v.State != "offered" {
			return stale, nil
		}
		v.LeaseUntilMs = now + Lease.Milliseconds()
		return "", j.record(tx, now, "running", "接单已落盘，允许执行端读取本次输入")
	}
	if v.State != "running" {
		return stale, nil
	}
	switch f.Failure {
	case "unavailable":
		return "", j.record(tx, now, "queued", "执行端资源或工具变化，重新分配")
	case "invalid_input":
		return "", j.record(tx, now, "failed", "执行端无法验证输入或生成有效报告")
	case "":
	default:
		return "执行结果状态无效", nil
	}
	if f.ElapsedMs > uint64(Lease.Milliseconds()) || !route.Verify(j.input, f) {
		return "核心复核不通过", j.record(tx, now, "failed", "报告与原快照复算结果不一致，未交付")
	}
	v.Report, v.Digest, v.ElapsedMs = f.Report, f.Digest, f.ElapsedMs
	return "", j.record(tx, now, "ready", "核心复算一致，报告可审阅，原件保持不变")
}

func fingerprint(req *wire.Request) string {
	return task.SHA(string(pack(&wire.Request{Operation: req.Operation})))
}

// Acknowledgements and authoritative changes commit together. Replay returns
// the original decision, but never the original, potentially obsolete lease.
func (s *Store) command(tx *sql.Tx, now int64, who string, members []*wire.Member, req *wire.Request) (string, error) {
	if req.Operation == nil {
		return "", nil
	}
	hash := fingerprint(req)
	var old, reason string
	err := tx.QueryRow("SELECT fingerprint,rejection FROM receipts WHERE device=? AND grant_id=? AND command=?", who, req.Grant, req.Command).Scan(&old, &reason)
	if err == nil {
		if old != hash {
			return "命令编号已用于不同的内容", nil
		}
		return reason, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	switch op := req.Operation.(type) {
	case *wire.Request_Submit:
		reason, err = submit(tx, now, who, s.Identity.Card.ID, members, op.Submit)
	case *wire.Request_Control:
		reason, err = control(tx, now, who, req.Grant, op.Control)
	case *wire.Request_Accept:
		reason, err = advance(tx, now, who, req.Grant, op.Accept, nil)
	case *wire.Request_Finish:
		if op.Finish == nil {
			return "", ErrInvalid
		}
		reason, err = advance(tx, now, who, req.Grant, op.Finish.Assignment, op.Finish)
	default:
		return "", ErrInvalid
	}
	if err != nil {
		return "", err
	}
	_, err = tx.Exec("INSERT INTO receipts VALUES(?,?,?,?,?)", who, req.Grant, req.Command, hash, reason)
	return reason, err
}

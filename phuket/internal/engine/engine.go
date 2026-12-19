// Package engine runs the single-device M1 task loop. Only Control can
// authorize publication. Model responses are input to a closed tool contract.
package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/local"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
)

type Model interface {
	Identity() string
	Plan(ctx context.Context, goal string, tools []string) ([]string, int, error)
	Compose(ctx context.Context, goal, facts string) (string, int, error)
}

type Engine struct {
	store   *local.Store
	model   Model
	mu      sync.Mutex
	stepMu  sync.Mutex
	active  string
	stop    context.CancelFunc
	wake    chan struct{}
	changed chan struct{}
}

type Control struct {
	ID       string `json:"id"`
	Revision int64  `json:"revision"`
	Action   string `json:"action"`
	Digest   string `json:"digest,omitempty"`
}

func New(store *local.Store, model Model) (*Engine, error) {
	e := &Engine{store: store, model: model, wake: make(chan struct{}, 1), changed: make(chan struct{})}
	pending, err := store.Interrupted()
	if err != nil {
		return nil, err
	}
	for _, job := range pending {
		i := job.Next()
		if i < 0 {
			return nil, errors.New("活动任务缺少步骤")
		}
		job.Steps[i].Status = "pending"
		state, note := "queued", "重启后从上次确认的步骤继续"
		if job.State == "pausing" {
			state, note = "paused", "已恢复暂停状态"
		}
		if job.NeedsModel(job.Steps[i].Tool) {
			state, note = "uncertain", "模型请求被中断，可能已计费。请核实后决定是否重试"
			job.UnknownUsage = true
			job.Error = note
		}
		job.State = state
		if _, err = store.Change(job, note); err != nil {
			return nil, err
		}
	}
	return e, nil
}

func (e *Engine) Provider() string {
	if e.model == nil {
		return ""
	}
	return e.model.Identity()
}

// Changed returns an edge-triggered signal. Subscribe before reading the
// event cursor to avoid gaps between an HTTP read and a later long poll.
func (e *Engine) Changed() <-chan struct{} {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.changed
}
func (e *Engine) signal() {
	close(e.changed)
	e.changed = make(chan struct{})
	select {
	case e.wake <- struct{}{}:
	default:
	}
}
func (e *Engine) change(t task.Task, note string) (task.Task, error) {
	updated, err := e.store.Change(t, note)
	if err == nil {
		e.signal()
	}
	return updated, err
}
func (e *Engine) Submit(req task.Request) (task.Task, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, err := e.store.Create(req, e.Provider())
	if err == nil {
		e.signal()
	}
	return t, err
}

func (e *Engine) Control(c Control) (task.Task, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	t, err := e.store.Get(c.ID)
	if err != nil {
		return task.Task{}, err
	}
	if t.Revision != c.Revision {
		return task.Task{}, local.ErrConflict
	}
	can := func(states ...string) bool { return slices.Contains(states, t.State) }
	invalid := errors.New("这个状态不允许该操作")
	note := ""
	switch c.Action {
	case "pause":
		switch t.State {
		case "active":
			t.State, note = "pausing", "本步结束后暂停，不再派发新步骤"
		case "queued":
			t.State, note = "paused", "已暂停，保留当前进度"
		default:
			return task.Task{}, invalid
		}
	case "resume":
		if !can("paused", "blocked") {
			return task.Task{}, invalid
		}
		if t.State == "blocked" && t.Provider != e.Provider() {
			return task.Task{}, errors.New("请先恢复此次任务授权的模型")
		}
		t.State, note = "queued", "继续未完成的步骤"
		if t.Next() < 0 {
			t.State, note = "review", "验证完成，等待本人决定"
		}
		t.Error = ""
	case "confirm_retry":
		if !can("uncertain") || t.Provider != e.Provider() {
			return task.Task{}, invalid
		}
		t.State, t.Error, note = "queued", "", "本人确认重试可能已计费的模型步骤"
	case "cancel", "revoke":
		if !can("queued", "active", "pausing", "paused", "review", "blocked", "uncertain", "failed") {
			return task.Task{}, invalid
		}
		if t.State == "active" || t.State == "pausing" {
			if i := t.Next(); i >= 0 {
				t.Steps[i].Status = "stopped"
				if t.NeedsModel(t.Steps[i].Tool) {
					t.UnknownUsage = true
				}
			}
		}
		t.State, note = "cancelled", "任务取消，已发出的模型请求可能计费"
		if c.Action == "revoke" {
			t.State, note = "revoked", "已撤销本次处理授权，移除输入快照和草稿"
		}
	case "approve", "reject":
		if !can("review") || c.Digest == "" || c.Digest != t.Digest {
			return task.Task{}, local.ErrConflict
		}
		if c.Action == "reject" {
			t.State, note = "rejected", "已拒绝，不保存成果文件"
			break
		}
		raw, err := e.store.Body(t.ID)
		if err != nil {
			return task.Task{}, err
		}
		if err = t.Verify(raw); err != nil {
			return task.Task{}, err
		}
		t.State, note = "writing", "本人已确认当前版本，准备保存到专用成果目录"
	default:
		return task.Task{}, invalid
	}
	updated, err := e.change(t, note)
	if err == nil && e.active == t.ID && e.stop != nil && (t.State == "cancelled" || t.State == "revoked") {
		e.stop()
	}
	return updated, err
}

func (e *Engine) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		err := e.Step(ctx)
		if errors.Is(err, local.ErrMissing) {
			select {
			case <-ctx.Done():
				return nil
			case <-e.wake:
				continue
			}
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Step is one durable transition pair. A pause during I/O takes effect at
// the next boundary. A revoked task cannot accept a late model response.
func (e *Engine) Step(ctx context.Context) error {
	e.stepMu.Lock()
	defer e.stepMu.Unlock()
	e.mu.Lock()
	job, err := e.store.Next()
	if err != nil {
		e.mu.Unlock()
		return err
	}
	if job.State == "writing" {
		defer e.mu.Unlock()
		return e.publish(job)
	}
	i := job.Next()
	if i < 0 {
		e.mu.Unlock()
		return errors.New("任务没有待执行步骤")
	}
	tool := job.Steps[i].Tool
	if job.NeedsModel(tool) && e.Provider() != job.Provider {
		job.State, job.Error = "blocked", "等待原模型配置，无需模型的任务仍可运行"
		_, err = e.change(job, job.Error)
		e.mu.Unlock()
		return err
	}
	if job.NeedsModel(tool) {
		job.Attempts++
	}
	job.State = "active"
	job.Steps[i].Status = "active"
	job, err = e.change(job, "开始"+Name(tool))
	if err != nil {
		e.mu.Unlock()
		return err
	}
	work, cancel := context.WithTimeout(ctx, 90*time.Second)
	e.active, e.stop = job.ID, cancel
	e.mu.Unlock()

	raw, readErr := e.store.Body(job.ID)
	tokens := 0
	if readErr == nil {
		readErr = job.CheckInput(raw)
	}
	if readErr == nil {
		tokens, readErr = e.execute(work, &job, tool, raw)
	}
	cancel()

	e.mu.Lock()
	defer e.mu.Unlock()
	e.active, e.stop = "", nil
	live, err := e.store.Get(job.ID)
	if err != nil {
		return err
	}
	if live.State != "active" && live.State != "pausing" {
		return nil
	}
	job.Revision = live.Revision
	if tokens < 0 {
		job.UnknownUsage = true
	} else {
		job.Tokens += tokens
	}
	step := &job.Steps[i]
	if readErr != nil {
		job.State = "failed"
		step.Status = "failed"
		job.Error = readErr.Error()
		if job.NeedsModel(tool) && tokens < 0 {
			job.State = "uncertain"
			step.Status = "pending"
			job.Error = "模型调用未确认，重试可能产生额外费用"
		}
		_, err = e.change(job, job.Error)
		return err
	}
	step.Status = "done"
	note := Name(tool) + "已完成"
	switch tool {
	case "plan":
		step.Summary = fmt.Sprintf("已核准 %d 个步骤", len(job.Steps)-1)
	case "fingerprint":
		step.Summary = fmt.Sprintf("%d 字节，快照一致", job.Size)
	case "statistics":
		step.Summary = "本机计算，保留统计依据"
	case "compose":
		step.Summary = "已生成 Markdown 草稿"
	case "verify":
		step.Summary = "已校验输入与草稿完整性"
		if job.Mode == "analyze" && strings.Contains(job.Facts, "| 合计 |") {
			step.Summary = "已复算行列数、非空计数与合计"
		}
		if job.Model {
			step.Summary += "，模型结论仍需本人审阅"
		}
	}
	job.State = "queued"
	if live.State == "pausing" {
		job.State, note = "paused", "已完成当前步骤，按要求暂停"
	} else if job.Next() < 0 {
		job.State, note = "review", "验证完成，等待你审阅草稿"
	}
	_, err = e.change(job, note)
	return err
}

func (e *Engine) execute(ctx context.Context, t *task.Task, tool, raw string) (int, error) {
	switch tool {
	case "plan":
		tools := t.Tools()
		used := 0
		if t.Model {
			var err error
			tools, used, err = e.model.Plan(ctx, t.Goal, tools)
			if err != nil {
				return used, err
			}
		}
		return used, t.Plan(tools)
	case "statistics":
		return 0, t.Measure(raw)
	case "fingerprint":
		return 0, t.CheckInput(raw)
	case "compose":
		if err := t.CheckEvidence(raw); err != nil {
			return 0, err
		}
		answer := ""
		used := 0
		if t.Model {
			// Never pass file content or the full task to the connector.
			var err error
			answer, used, err = e.model.Compose(ctx, t.Goal, t.Facts)
			if err != nil {
				return used, err
			}
		}
		return used, t.Compose(answer)
	case "verify":
		return 0, t.Verify(raw)
	default:
		return 0, errors.New("拒绝未登记的工具")
	}
}
func (e *Engine) publish(t task.Task) error {
	raw, err := e.store.Body(t.ID)
	if err == nil {
		err = t.Verify(raw)
	}
	if err == nil {
		t.Output, err = e.store.Publish(t)
	}
	note := "报告已保存，重新读取后摘要一致"
	if err != nil {
		t.State, t.Error = "failed", "保存或复核失败，请检查成果目录和原有文件"
		if errors.Is(err, local.ErrChanged) {
			t.Error = local.ErrChanged.Error()
		}
		note = t.Error
	} else {
		t.State = "done"
	}
	_, err = e.change(t, note)
	return err
}
func Name(tool string) string {
	return map[string]string{"plan": "任务规划", "fingerprint": "核对快照", "statistics": "文件统计", "compose": "生成草稿", "verify": "独立校验"}[tool]
}

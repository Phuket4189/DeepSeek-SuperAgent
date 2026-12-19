package snapshot

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
)

// Reader exposes only content-addressed inputs. The executor cannot provide
// a test command, a working directory, or a network endpoint.
type Reader interface {
	Read(path string) ([]byte, error)
	Info(path string) (File, bool)
}
type candidateReader struct {
	ctx context.Context
	s   *Store
	m   Manifest
}

func (r candidateReader) Read(name string) ([]byte, error) {
	f, ok := r.m.File(name)
	if !ok {
		return nil, os.ErrNotExist
	}
	return r.s.bytes(r.ctx, f)
}
func (r candidateReader) Info(name string) (File, bool) {
	f, ok := r.m.File(name)
	f.Chunks = slices.Clone(f.Chunks)
	return f, ok
}

type Check struct {
	Name   string
	Covers []string
	Run    func(context.Context, Reader) error
}
type Suite struct {
	// Supplied only by the trusted target. Version changes when a test,
	// toolchain or its immutable configuration changes.
	Version string
	// Units map each path to its direct dependencies. An explicit empty
	// entry means the unit has no dependencies.
	Units  map[string][]string
	Checks []Check
}
type Result struct {
	Check  string `json:"check"`
	Passed bool   `json:"passed"`
}
type Evidence struct {
	Version   string   `json:"suite"`
	Platform  string   `json:"platform"`
	Candidate string   `json:"candidate"`
	All       bool     `json:"full"`
	Why       string   `json:"reason"`
	Results   []Result `json:"results"`
}

func (e Evidence) Passed() bool {
	return len(e.Results) > 0 && !slices.ContainsFunc(e.Results, func(r Result) bool { return !r.Passed })
}

func selectTests(suite Suite, edits []Edit) ([]Check, bool, error) {
	if len(suite.Checks) == 0 {
		return nil, true, nil
	}
	if strings.TrimSpace(suite.Version) == "" || len(suite.Version) > 120 || task.Sensitive(suite.Version) {
		return nil, false, ErrUnsafe
	}
	reverse := map[string][]string{}
	for unit, deps := range suite.Units {
		if exclusion(unit) != "" {
			return nil, false, ErrUnsafe
		}
		for _, dep := range deps {
			if exclusion(dep) != "" {
				return nil, false, ErrUnsafe
			}
			reverse[dep] = append(reverse[dep], unit)
		}
	}
	selected := map[string]bool{}
	names := map[string]bool{}
	for _, verify := range suite.Checks {
		if names[verify.Name] || strings.TrimSpace(verify.Name) == "" || len(verify.Name) > 120 || task.Sensitive(verify.Name) || verify.Run == nil {
			return nil, false, ErrUnsafe
		}
		names[verify.Name] = true
		if err := checkNames(verify.Covers); err != nil {
			return nil, false, err
		}
		if len(verify.Covers) == 0 {
			selected[verify.Name] = true
		}
	}
	all := false
	for _, edit := range edits {
		if _, known := suite.Units[edit.Path]; !known {
			all = true
			break
		}
		reach := map[string]bool{edit.Path: true}
		work := []string{edit.Path}
		for len(work) > 0 {
			name := work[0]
			work = work[1:]
			for _, dep := range reverse[name] {
				if !reach[dep] {
					reach[dep] = true
					work = append(work, dep)
				}
			}
		}
		covered := false
		for _, verify := range suite.Checks {
			if slices.ContainsFunc(verify.Covers, func(p string) bool { return reach[p] }) {
				selected[verify.Name] = true
				covered = true
			}
		}
		if !covered {
			all = true
			break
		}
	}
	var ordered []Check
	for _, c := range suite.Checks {
		if all || selected[c.Name] {
			ordered = append(ordered, c)
		}
	}
	return ordered, all, nil
}
func (s *Store) verifyCandidate(ctx context.Context, suite Suite, p Plan) (Evidence, error) {
	e := Evidence{Candidate: p.Candidate, Version: suite.Version, Platform: runtime.GOOS + "/" + runtime.GOARCH + " " + runtime.Version()}
	m, err := s.Verified(ctx, p.Candidate)
	if err != nil {
		return e, err
	}
	tests, all, err := selectTests(suite, p.Edits)
	if err != nil {
		return e, err
	}
	e.All = all
	e.Why = "按直接和间接依赖检查"
	if all {
		e.Why = "影响范围不完整，改为检查全部登记项"
	}
	if len(tests) == 0 {
		e.Why = "目标端没有可用的验收检查"
	}
	for _, check := range tests {
		if err = ctx.Err(); err != nil {
			return e, err
		}
		passed := check.Run(ctx, candidateReader{ctx, s, m}) == nil
		e.Results = append(e.Results, Result{Check: check.Name, Passed: passed})
	}
	return e, ctx.Err()
}

// Review covers the original authorization and all three versions. A UI
// decision should carry Review.ID(), never just a task label.
type Review struct {
	Policy   string   `json:"policy"`
	Plan     Plan     `json:"plan"`
	Evidence Evidence `json:"evidence"`
	State    string   `json:"state"`
}

func (r Review) ID() string { return hash(encode(r)) }

type Target struct {
	store    *Store
	dir      string
	dirInfo  os.FileInfo
	delivery Delivery
	suite    Suite
	policy   string
	// Tests can interrupt the handoff at a specific durable boundary.
	interrupt func(phase string, index int) error
}

func (s *Store) Bind(dir string, d Delivery, suite Suite) (*Target, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(dir) || !disjoint(s.dir, dir) {
		return nil, ErrUnsafe
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return nil, ErrUnsafe
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	actual, err := os.Stat(dir)
	if err != nil || !os.SameFile(st, actual) {
		return nil, ErrChanged
	}
	d.Writable = slices.Clone(d.Writable)
	d.Options.Assets = slices.Clone(d.Options.Assets)
	d.Options.Required = slices.Clone(d.Options.Required)
	pinned := Suite{Version: suite.Version, Units: map[string][]string{}, Checks: slices.Clone(suite.Checks)}
	for unit, dependencies := range suite.Units {
		pinned.Units[unit] = slices.Clone(dependencies)
	}
	for n, c := range pinned.Checks {
		pinned.Checks[n].Covers = slices.Clone(c.Covers)
	}
	if _, _, err = selectTests(pinned, nil); err != nil {
		return nil, err
	}
	// The local path is included only in the commitment, never in a report.
	policy := hash(encode([]any{d, dir, s.scope, pinned.Version, pinned.Units}))
	return &Target{store: s, dir: dir, dirInfo: actual, delivery: d, suite: pinned, policy: policy}, nil
}
func (t *Target) stillHere() error {
	st, err := os.Lstat(t.dir)
	if err != nil || !st.IsDir() || !os.SameFile(st, t.dirInfo) {
		return ErrChanged
	}
	return nil
}
func (t *Target) Prepare(ctx context.Context, returned string) (Review, error) {
	if err := t.stillHere(); err != nil {
		return Review{}, err
	}
	d := t.delivery
	c, err := t.store.CaptureAgainst(ctx, d.Start, t.dir, d.Options)
	if err != nil {
		return Review{}, err
	}
	plan, err := t.store.propose(ctx, d, c.Manifest.ID(), returned)
	if err != nil {
		return Review{}, err
	}
	review := Review{Policy: t.policy, Plan: plan}
	switch {
	case len(plan.Conflicts) > 0:
		review.State = "conflict"
	case len(plan.Edits) == 0:
		review.State = "unchanged"
	default:
		proof, err := t.store.verifyCandidate(ctx, t.suite, plan)
		if err != nil {
			return Review{}, err
		}
		review.Evidence = proof
		switch {
		case len(proof.Results) == 0:
			review.State = "unverified"
		case !proof.Passed():
			review.State = "failed"
		case d.Origin == "discovered" || !d.Auto:
			review.State = "review"
		default:
			review.State = "eligible"
		}
	}
	return review, t.stillHere()
}

var (
	ErrApproval   = errors.New("需要本人对本次候选版本作出决定")
	ErrUnverified = errors.New("候选版本存在冲突、没有可用检查或验收未通过")
	ErrUncertain  = errors.New("写入回执不明，停止并保留双方版本")
)

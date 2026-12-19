// Package route implements the fixed-core selector and deterministic workers.
// Matching has a hard eligibility phase, then ranks eligible devices only.
package route

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"google.golang.org/protobuf/proto"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/pair"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

var (
	observed = []string{"git", "go", "python3", "node", "xcodebuild", "gradle", "sdkmanager", "hdc"}
	systems  = []string{"darwin", "linux", "windows"}
	ErrInput = errors.New("不支持这项跨端任务或输入不完整")
)

// Measure observes totals and command availability. It never starts any
// developer tools or sends their paths, arguments, usernames, or environment.
func Measure(ctx context.Context, tools []string) *wire.Capability {
	c := &wire.Capability{Os: runtime.GOOS, Arch: runtime.GOARCH, Cores: uint32(runtime.NumCPU()), Tools: slices.Clone(tools)}
	for _, name := range observed {
		if _, err := exec.LookPath(name); err == nil {
			c.Installed = append(c.Installed, name)
		}
	}
	m, err := mem.VirtualMemoryWithContext(ctx)
	if err != nil || m == nil || m.Total == 0 || m.Available > m.Total {
		return c
	}
	usage, err := cpu.PercentWithContext(ctx, 160*time.Millisecond, false)
	if err != nil || len(usage) != 1 || math.IsNaN(usage[0]) || usage[0] < 0 || usage[0] > 100 {
		return c
	}
	c.CpuPercent = uint32(math.Round(usage[0]))
	c.AvailableMib = m.Available >> 20
	c.TotalMib = m.Total >> 20
	c.Sampled = true
	return c
}

// The client may narrow an operator grant further, but never extend it.
func Valid(c *wire.Capability, granted []string) bool {
	if c != nil && (c.TotalMib > 1<<30 || c.TotalMib != 0 && c.AvailableMib > c.TotalMib) {
		return false
	}
	if c == nil || !slices.Contains(systems, c.Os) || !slices.Contains([]string{"amd64", "arm64", "386", "arm"}, c.Arch) || c.Cores == 0 || c.Cores > 4096 || c.CpuPercent > 100 || c.AvailableMib > 1<<30 || !pair.ValidTools(c.Tools) || len(c.Installed) > len(observed) {
		return false
	}
	for _, name := range c.Tools {
		if !slices.Contains(granted, name) {
			return false
		}
	}
	for j, name := range c.Installed {
		if !slices.Contains(observed, name) || slices.Contains(c.Installed[:j], name) {
			return false
		}
	}
	return true
}
func CanRun(c *wire.Capability, in *wire.Input) string {
	switch {
	case c == nil || !c.Sampled:
		return "缺少有效的资源读数"
	case !slices.Contains(c.Tools, in.Tool):
		return "未授权所需工具"
	case in.TargetOs != "" && c.Os != in.TargetOs:
		return "需要 " + in.TargetOs
	case c.AvailableMib < 256:
		return "可用内存低于 256 MiB"
	case c.CpuPercent >= 98:
		return "CPU 负载过高"
	}
	return ""
}
func Rank(members []*wire.Member, origin string, input *wire.Input) (string, []*wire.Candidate) {
	var rows []*wire.Candidate
	var chosen string
	var highest int32
	for _, m := range members {
		c := m.Capability
		r := &wire.Candidate{Device: m.Audience.Device, Label: m.Label}
		rows = append(rows, r)
		switch {
		case !m.Online:
			r.Reason = "心跳过期或尚未连接"
		case m.Busy:
			r.Reason = "已有在途任务"
		default:
			r.Reason = CanRun(c, input)
		}
		if r.Reason != "" {
			continue
		}
		r.Eligible = true
		r.Score = int32((100-c.CpuPercent)*4+min(c.Cores, 24)*3) + int32(min(c.AvailableMib/32, 256))
		r.Reason = fmt.Sprintf("%s · CPU %d%% · 可用内存 %d MiB", c.Os, c.CpuPercent, c.AvailableMib)
		if input.PreferOther && origin != r.Device {
			r.Score += 800
			r.Reason += " · 优先其他设备"
		}
		if chosen == "" || r.Score > highest || r.Score == highest && r.Device < chosen {
			chosen, highest = r.Device, r.Score
		}
	}
	return chosen, rows
}

func Validate(in *wire.Input) error {
	if in == nil || len(in.Body) > wire.InputLimit || in.Sha256 != task.SHA(string(in.Body)) ||
		in.Tool != "hash" && in.Tool != "analyze" || (in.TargetOs != "" && !slices.Contains(systems, in.TargetOs)) || !wire.Known(in) {
		return ErrInput
	}
	return request(in).Validate()
}
func request(in *wire.Input) task.Request {
	return task.Request{Nonce: "fleet-job", Goal: in.Goal, Name: in.Filename, Body: string(in.Body), Mode: in.Tool}
}

// Compute is the only remote work surface. It has no shell, arbitrary path,
// socket, model, side-effect or project-write operation.
func Compute(input *wire.Input) (string, error) {
	if err := Validate(input); err != nil {
		return "", err
	}
	r := request(input)
	job, err := task.New(r, "")
	if err != nil {
		return "", err
	}
	if err = job.Plan(job.Tools()); err != nil {
		return "", err
	}
	if job.Mode == "analyze" {
		if err = job.Measure(r.Body); err != nil {
			return "", err
		}
	}
	if err = job.CheckEvidence(r.Body); err != nil {
		return "", err
	}
	if err = job.Compose(""); err != nil {
		return "", err
	}
	if err = job.Verify(r.Body); err != nil {
		return "", err
	}
	if len(job.Draft) > 80<<10 {
		return "", ErrInput
	}
	return job.Draft, nil
}
func Finish(w *wire.Work, c *wire.Capability) *wire.Finish {
	started := time.Now()
	f := &wire.Finish{Assignment: proto.Clone(w.Assignment).(*wire.Attempt)}
	if w.Input == nil || w.Input.Tool != w.Tool || Validate(w.Input) != nil {
		f.Failure = "invalid_input"
		return f
	}
	f.InputSha256 = w.Input.Sha256
	if CanRun(c, w.Input) != "" {
		f.Failure = "unavailable"
		return f
	}
	report, err := Compute(w.Input)
	if err != nil {
		f.Failure = "invalid_input"
		return f
	}
	f.Report, f.Digest = report, task.SHA(report)
	f.ElapsedMs = uint64(time.Since(started).Milliseconds())
	return f
}

// Independently reconstruct the deterministic answer from the original
// snapshot. Reported hashes alone cannot establish correctness.
func Verify(in *wire.Input, f *wire.Finish) bool {
	if f == nil || in == nil || f.Failure != "" || len(f.Report) > 80<<10 || f.Digest != task.SHA(f.Report) || in.Sha256 != f.InputSha256 || strings.TrimSpace(f.Report) == "" {
		return false
	}
	want, err := Compute(in)
	return err == nil && want == f.Report
}

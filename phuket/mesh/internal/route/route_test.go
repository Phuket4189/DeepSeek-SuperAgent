package route

import (
	"strings"
	"testing"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
)

func member(id, os string, cpu uint32, ram uint64) *wire.Member {
	return &wire.Member{Audience: &wire.Audience{Device: id}, Online: true, Capability: &wire.Capability{
		Os: os, Arch: "amd64", Tools: []string{"analyze", "hash"}, Sampled: true, Cores: 8, CpuPercent: cpu, AvailableMib: ram}}
}
func sample() *wire.Input {
	raw := "name,total\na,12\nb,34\n"
	return &wire.Input{Tool: "analyze", Goal: "统计", Filename: "orders.csv", Body: []byte(raw), Sha256: task.SHA(raw)}
}
func TestEligibilityBeforePreference(t *testing.T) {
	a, b, c := member("A", "darwin", 76, 520), member("B", "linux", 24, 4096), member("C", "windows", 14, 7000)
	all := []*wire.Member{c, b, a}
	in := sample()
	want := func(s string) {
		t.Helper()
		got, reasons := Rank(all, "C", in)
		if got != s || len(reasons) != len(all) {
			t.Fatalf("want=%s got=%s %v", s, got, reasons)
		}
	}
	want("C")
	in.PreferOther = true
	want("B")
	in.TargetOs = "darwin"
	want("A")
	a.Capability.AvailableMib = 120
	want("")
	in.TargetOs = ""
	b.Capability.Tools = []string{"hash"}
	want("C")
	c.Busy = true
	want("")
	b.Capability.Tools = []string{"analyze"}
	b.Online = false
	want("")
	b.Online = true
	b.Capability.Sampled = false
	want("")
	b.Capability.Sampled = true
	b.Capability.CpuPercent = 99
	want("")
	b.Capability.CpuPercent = 11
	want("B")
	c.Busy = false
	c.Capability.CpuPercent = 11
	c.Capability.AvailableMib = 4096
	in.PreferOther = false
	want("B")
}
func TestLocalProbe(t *testing.T) {
	c := Measure(t.Context(), []string{"hash"})
	if !Valid(c, []string{"hash"}) || Valid(c, nil) {
		t.Fatal("invalid local probe", c)
	}
	if c.Sampled {
		t.Logf("live sample available on %s/%s", c.Os, c.Arch)
	} else {
		t.Log("platform did not expose metrics; scheduler must exclude it")
	}
	c.Installed = []string{"shell --command"}
	if Valid(c, []string{"hash"}) {
		t.Fatal("arbitrary program accepted")
	}
}
func TestReceiptMustBeReproducible(t *testing.T) {
	i := sample()
	w := &wire.Work{Input: i, Assignment: &wire.Attempt{Task: "t", Attempt: "a"}, Tool: i.Tool}
	result := Finish(w, member("B", "linux", 25, 1240).Capability)
	if !Verify(i, result) {
		t.Fatal(result.Failure)
	}
	result.Report = strings.ReplaceAll(result.Report, "| 46 |", "| 36 |")
	result.Digest = task.SHA(result.Report)
	if Verify(i, result) {
		t.Fatal("false receipt accepted")
	}
	for _, edit := range []func(*wire.Input){
		func(i *wire.Input) { i.Goal = "password=hidden" },
		func(i *wire.Input) { i.Tool = "shell" },
		func(i *wire.Input) { i.Filename = "../file.csv" },
		func(i *wire.Input) { i.TargetOs = "unsupported" },
		func(i *wire.Input) { i.Body = make([]byte, wire.InputLimit+1); i.Sha256 = task.SHA(string(i.Body)) },
		func(i *wire.Input) { i.Sha256 = "changed" },
	} {
		in := sample()
		edit(in)
		if _, err := Compute(in); err == nil {
			t.Fatal("invalid job accepted")
		}
	}
}

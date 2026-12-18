package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestToolsAndChecksums(t *testing.T) {
	if got := sieve(5000000); got != 348513 {
		t.Fatalf("unexpected prime count: %d", got)
	}
	a := &agent{}
	text, _, err := a.execute(context.Background(), job{Action: "hash", Filename: "input.txt", Filetext: "abc"})
	if err != nil || !strings.Contains(text, "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad") {
		t.Fatal("incorrect hash result")
	}
	if _, _, err := a.execute(context.Background(), job{Action: "run-unknown"}); err == nil {
		t.Fatal("unexpected tool was accepted")
	}
}
func TestAnalyze(t *testing.T) {
	for _, tc := range []struct {
		name, body, includes string
		wantErr              bool
	}{
		{"table.csv", "\ufeff产品,数量,金额\r\nA,2,3.5\r\n\"B,C\",,7.5\r\n", "| 金额 | 2 | 0 | 11 | 5.5 | 3.5 | 7.5 |", false},
		{"sales.TSV", "date\tcount\n2025\t3\n2026\t\n", "| count | 1 | 1 | 3 | 3 | 3 | 3 |", false},
		{"bad.csv", "a,b\n1,2,3", "", true},
		{"test.md", "中文\n下一行\n", "行数：2", false},
		{"invalid.txt", "\xff", "", true},
		{"binary.log", "\x00", "", true},
		{"huge.txt", strings.Repeat("x", maxAttachment+1), "", true},
		{"empty.txt", "", "字符数：0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := analyze(tc.name, tc.body)
			if (err != nil) != tc.wantErr || !strings.Contains(got, tc.includes) {
				t.Fatalf("analyze()=%q, %v", got, err)
			}
		})
	}
}
func TestNoOverwriteOrTraversal(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "outputs"), 0700); err != nil {
		t.Fatal(err)
	}
	digest, err := writeDocument(dir, "task-1-linux.md", "my notes")
	if err != nil || digest != sha("my notes") {
		t.Fatal("missing digest")
	}
	for _, name := range []string{"task-1-linux.md", "../escape.md", "example.sh", "/home/user/file.md"} {
		if _, err := writeDocument(dir, name, "other notes"); err == nil {
			t.Fatalf("unexpected write to %s", name)
		}
	}
	b, err := os.ReadFile(filepath.Join(dir, "outputs", "task-1-linux.md"))
	if err != nil || string(b) != "my notes" {
		t.Fatal("original document changed")
	}
}
func TestSymlinkOutputRejected(t *testing.T) {
	dir := t.TempDir()
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "outputs")); err != nil {
		t.Skip("cannot create symlink on this platform")
	}
	if _, err := writeDocument(dir, "task-1-linux.md", "notes"); err == nil {
		t.Fatal("followed a symlink")
	}
}
func TestReportAssembly(t *testing.T) {
	a := &agent{root: t.TempDir(), name: "linux", hw: hardware{last: time.Now(), load: 5, ram: 4096, free: 28}}
	if err := os.Mkdir(filepath.Join(a.root, "outputs"), 0700); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	raw, _, err := a.execute(ctx, job{Action: "report"})
	var first sample
	if err != nil || json.Unmarshal([]byte(raw), &first) != nil || first.Primes != 348513 {
		t.Fatal("invalid sample")
	}
	first.Micros = 24000
	first.Label = "Node A"
	second := first
	second.Micros = 17000
	second.FreeGB = 20
	second.Label = "Node B"
	second.GPU = "Test GPU"
	text, digest, err := a.execute(ctx, job{Action: "report", Task: 12, Samples: []sample{first, second}})
	if err != nil || sha(text) != digest || !strings.Contains(text, "**Node B**") || !strings.Contains(text, "Test GPU") || !strings.Contains(text, "**Node A**") {
		t.Fatal(text, err)
	}
	second.Primes = 42
	if _, err := renderReport([]sample{first, second}, time.Now()); err == nil {
		t.Fatal("accepted incorrect sample")
	}
}
func TestCPUPercent(t *testing.T) {
	h := hardware{}
	if h.calculate(150, 200) != 0 || h.calculate(225, 300) != 25 || h.calculate(10, 20) != 0 {
		t.Fatal("unexpected CPU delta handling")
	}
}

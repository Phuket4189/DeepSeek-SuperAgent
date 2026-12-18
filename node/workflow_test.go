package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVerifiedDeliveryAndReplay(t *testing.T) {
	a := &agent{name: "mac", root: t.TempDir()}
	if err := os.Mkdir(filepath.Join(a.root, "outputs"), 0700); err != nil {
		t.Fatal(err)
	}
	j := job{Action: "publish", Task: 12, Filetext: "# 验证\n内容\n", Step: 3}
	if _, _, err := a.execute(context.Background(), j); err == nil {
		t.Fatal("missing digest accepted")
	}
	j.InputDigest = sha(j.Filetext)
	for i := 0; i < 2; i++ {
		text, d, err := a.execute(context.Background(), j)
		if err != nil || text != j.Filetext || d != j.InputDigest {
			t.Fatalf("attempt %d, %v", i, err)
		}
	}
	first := j.Filetext
	j.Filetext = "modified"
	if _, _, err := a.execute(context.Background(), j); err == nil {
		t.Fatal("accepted altered input")
	}
	j.InputDigest = sha(j.Filetext)
	if _, _, err := a.execute(context.Background(), j); err == nil {
		t.Fatal("overwrote original")
	}
	b, err := os.ReadFile(filepath.Join(a.root, "outputs", "task-12-mac.md"))
	if err != nil || string(b) != first {
		t.Fatal("original lost")
	}
	j.Action = "verify"
	if got, _, err := a.execute(context.Background(), j); err != nil || got != j.InputDigest {
		t.Fatal("digest verification failed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := a.execute(ctx, j); err == nil {
		t.Fatal("cancelled step still ran")
	}
}

func TestSelftestRunsToolsInIsolatedDirectory(t *testing.T) {
	root := t.TempDir()
	a := &agent{name: "linux", root: root}
	body := "品类,数量\n甲,10\n乙,11\n丙,16\n"
	result, _, err := a.execute(context.Background(), job{Action: "selftest", Filetext: body, InputDigest: sha(body)})
	if err != nil {
		t.Fatal(err)
	}
	var response struct {
		Analysis, Source, File string
		Primes                 int
	}
	if err = json.Unmarshal([]byte(result), &response); err != nil {
		t.Fatal(err)
	}
	if response.File != sha(response.Analysis) || response.Source != sha(body) || response.Primes != 9592 || !strings.Contains(response.Analysis, "| 数量 | 3 | 0 | 37 |") {
		t.Fatal("bad self-test evidence")
	}
	if entries, err := os.ReadDir(root); err != nil || len(entries) != 0 {
		t.Fatal("self-test files remain")
	}
}

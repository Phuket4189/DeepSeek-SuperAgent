package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Test-only adapter for evals/contract.py. Runs real worker logic against a
// throwaway workspace and the same JSON envelopes used on the SSH connection.
func TestLocalContract(t *testing.T) {
	if os.Getenv("SUPERAGENT_CONTRACT") != "1" {
		t.Skip("run with make integration")
	}
	var input struct {
		Node string
		Job  job
	}
	if err := json.NewDecoder(io.LimitReader(os.Stdin, maxFrame)).Decode(&input); err != nil {
		t.Fatal(err)
	}
	switch input.Node {
	case "mac", "linux", "windows":
	default:
		t.Fatal("bad fixture identity")
	}
	switch input.Job.Action {
	case "analyze", "hash", "publish", "verify", "selftest":
	default:
		t.Fatal("unsupported fixture tool")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	a := &agent{root: t.TempDir(), name: input.Node}
	if err := os.Mkdir(filepath.Join(a.root, "outputs"), 0700); err != nil {
		t.Fatal(err)
	}
	c := &connection{done: make(chan struct{}), send: make(chan []byte, 1), cancel: func() {}}
	a.link = c
	completed := make(chan struct{})
	go func() { a.work(ctx, input.Job); close(completed) }()
	select {
	case <-ctx.Done():
		t.Fatal("timed out waiting for worker")
	case line := <-c.send:
		var request struct {
			ID   uint64
			Op   string
			Data json.RawMessage
		}
		if err := json.Unmarshal(line, &request); err != nil || request.Op != "finish" {
			t.Fatal("expected a result")
		}
		if input.Job.Action == "publish" {
			name := fmt.Sprintf("task-%d-%s.md", input.Job.Task, input.Node)
			actual, err := os.ReadFile(filepath.Join(a.root, "outputs", name))
			if err != nil || !bytes.Equal(actual, []byte(input.Job.Filetext)) {
				t.Fatal("file changed on disk")
			}
		}
		ch, found := c.pending.Load(request.ID)
		if !found {
			t.Fatal("missing pending call")
		}
		ch.(chan envelope) <- envelope{ID: request.ID, OK: true}
		fmt.Printf("CONTRACT %s\n", request.Data)
	}
	select {
	case <-completed:
	case <-ctx.Done():
		t.Fatal("worker did not accept acknowledgement")
	}
}

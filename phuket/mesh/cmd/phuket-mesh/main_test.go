package main

import (
	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/mesh/internal/wire"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlySnapshot(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "订单.csv")
	data := "n\r\n1\r\n"
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	b, err := snapshot(p)
	if err != nil || string(b) != data {
		t.Fatal("unexpected snapshot", err)
	}
	link := filepath.Join(dir, "link.csv")
	if os.Symlink(p, link) == nil {
		if _, err = snapshot(link); err == nil {
			t.Fatal("symlink read")
		}
	}
	if err = os.WriteFile(p, []byte(strings.Repeat("x", wire.InputLimit+1)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = snapshot(p); err == nil {
		t.Fatal("oversize")
	}
}
func TestInitBoundaries(t *testing.T) {
	t.Setenv("PHUKET_MESH_HOME", filepath.Join(t.TempDir(), "fleet"))
	for _, args := range [][]string{
		{"init", "--name", "Device", "--listen", "0.0.0.0:5556"},
		{"init", "--name", "A", "--tools", "analyze,analyze"},
		{"init", "--name", "A", "--tools", "shell"},
		{"init", "--name", "A", "--tools", "hash", "extra"},
	} {
		if run(args) == nil {
			t.Fatal("unsafe configuration accepted", args)
		}
	}
}

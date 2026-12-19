package snapshot

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func storage(t *testing.T, scope string) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "objects"), scope)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}
func put(t *testing.T, s *Store, name string, data []byte, binary bool) File {
	t.Helper()
	f := File{Path: name, Digest: hash(data), Size: int64(len(data)), Binary: binary}
	for len(data) > 0 {
		n := min(len(data), BlockSize)
		id := hash(data[:n])
		if err := s.write(false, id, data[:n]); err != nil {
			t.Fatal(err)
		}
		f.Chunks = append(f.Chunks, id)
		data = data[n:]
	}
	return f
}
func TestResumeAfterInterruptionAndPartialProgress(t *testing.T) {
	ctx := t.Context()
	scope := NewScope()
	a, b := storage(t, scope), storage(t, scope)
	if err := a.write(false, hash([]byte("a")), []byte("false")); !errors.Is(err, ErrCorrupt) {
		t.Fatal("invalid digest")
	}
	data := append(bytes.Repeat([]byte{42}, BlockSize), 1, 2, 3)
	f := put(t, a, "asset/image.bin", data, true)
	g := put(t, a, "b.txt", []byte("summary"), false)
	h := g
	h.Path = "notes/c.txt"
	empty := put(t, a, "z", nil, false)
	m := Manifest{Version: Format, Scope: scope, Files: []File{f, g, h, empty}}
	if err := a.publish(ctx, m); err != nil {
		t.Fatal(err)
	}
	if _, err := Transfer(ctx, a, storage(t, NewScope()), m.ID(), 0); !errors.Is(err, ErrScope) {
		t.Fatal("cross-scope reuse")
	}
	p, err := Transfer(ctx, a, b, m.ID(), 1)
	if err != nil || p.Complete || p.Total != 3 || p.Sent != 1 || len(p.Missing) != 2 || p.Bytes != BlockSize {
		t.Fatal(p, err)
	}
	if _, err = b.Verified(ctx, m.ID()); !errors.Is(err, ErrIncomplete) {
		t.Fatal("early publication", err)
	}
	if _, err = b.Materialize(ctx, m.ID(), filepath.Join(t.TempDir(), "early")); !errors.Is(err, ErrIncomplete) {
		t.Fatal("partial worktree")
	}
	// A new receiver process can infer the persisted transfer from disk.
	parent := filepath.Dir(b.dir)
	if err = b.Close(); err != nil {
		t.Fatal(err)
	}
	b, err = Open(parent, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	p, err = Transfer(ctx, a, b, m.ID(), 0)
	if err != nil || !p.Complete || p.Reused != 1 || p.Sent != 2 || p.Bytes != 10 {
		t.Fatal(p, err)
	}
	p, err = Transfer(ctx, a, b, m.ID(), 0)
	if err != nil || !p.Complete || p.Reused != 3 || p.Sent != 0 {
		t.Fatal(p, err)
	}
	work, err := b.Materialize(ctx, m.ID(), filepath.Join(t.TempDir(), "copies"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(work, "asset", "image.bin"))
	if err != nil || !bytes.Equal(raw, data) {
		t.Fatal("wrong asset")
	}
	f2 := put(t, a, "b.txt", []byte("delta"), false)
	v2 := m
	v2.Files = slices.Clone(m.Files)
	v2.Files[1] = f2
	if err = a.publish(ctx, v2); err != nil {
		t.Fatal(err)
	}
	p, err = Transfer(ctx, a, b, v2.ID(), 0)
	if err != nil || !p.Complete || p.Sent != 1 || p.Bytes != 5 {
		t.Fatal("delta", p, err)
	}
	path := filepath.Join(b.dir, objectName(false, f2.Chunks[0]))
	if err = os.WriteFile(path, []byte("wrong"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = b.Verified(ctx, v2.ID()); !errors.Is(err, ErrCorrupt) {
		t.Fatal("corruption accepted")
	}
	if p, err = Transfer(ctx, a, b, v2.ID(), 0); !errors.Is(err, ErrCorrupt) || p.Complete {
		t.Fatal("corrupt chunk silently replaced")
	}
	if _, err = b.Verified(ctx, m.ID()); err != nil {
		t.Fatal("independent version lost")
	}
}
func TestVerifyEntireFileAndCancellation(t *testing.T) {
	s := storage(t, NewScope())
	f := put(t, s, "empty.txt", []byte("ordinary"), false)
	m := Manifest{Version: Format, Scope: s.scope, Files: []File{f}}
	m.Files[0].Digest = hash([]byte("something else"))
	if err := s.publish(t.Context(), m); !errors.Is(err, ErrCorrupt) {
		t.Fatal("trusted chunks alone")
	}
	m.Files[0] = put(t, s, "data.txt", []byte("password=fixture"), false)
	if err := s.publish(t.Context(), m); !errors.Is(err, ErrUnsafe) {
		t.Fatal("recognized credential published")
	}
	m.Files[0] = f
	ctx, stop := context.WithCancel(t.Context())
	stop()
	if err := s.publish(ctx, m); !errors.Is(err, context.Canceled) {
		t.Fatal("published despite cancel")
	}
	if _, err := s.manifest("../elsewhere"); !errors.Is(err, ErrCorrupt) {
		t.Fatal("path used as digest")
	}
}

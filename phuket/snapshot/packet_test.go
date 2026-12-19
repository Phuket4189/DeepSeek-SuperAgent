package snapshot

import (
	"bytes"
	"errors"
	"testing"
)

func TestPacketResumeIntegrity(t *testing.T) {
	scope := NewScope()
	src := storage(t, scope)
	dst := storage(t, scope)
	dir := t.TempDir()
	writeFile(t, dir, "a.txt", "alpha")
	writeFile(t, dir, "b.txt", "bravo")
	id := manifest(t, src, dir, Options{})
	var wire bytes.Buffer
	p, err := src.Send(t.Context(), id, nil, &wire)
	if err != nil || p.Sent != 2 || p.Complete || p.Bytes != 10 {
		t.Fatal(p, err)
	}
	payload := wire.Bytes()
	if _, err = storage(t, NewScope()).Receive(t.Context(), id, bytes.NewReader(payload)); !errors.Is(err, ErrScope) {
		t.Fatal("foreign domain", err)
	}
	if _, err = dst.Receive(t.Context(), hash(nil), bytes.NewReader(payload)); !errors.Is(err, ErrCorrupt) {
		t.Fatal("unpinned version", err)
	}
	prefix, err := dst.Receive(t.Context(), id, bytes.NewReader(payload[:len(payload)-2]))
	if !errors.Is(err, ErrIncomplete) || prefix.Sent != 1 || len(prefix.Missing) != 1 || prefix.Complete {
		t.Fatal(prefix, err)
	}
	missing, err := dst.InspectPacket(t.Context(), id, bytes.NewReader(payload))
	if err != nil || missing.Reused != 1 || len(missing.Missing) != 1 {
		t.Fatal(missing, err)
	}
	corrupt := bytes.Clone(payload)
	corrupt[len(corrupt)-1] ^= 1
	if _, err = dst.Receive(t.Context(), id, bytes.NewReader(corrupt)); !errors.Is(err, ErrCorrupt) {
		t.Fatal("corrupt payload", err)
	}
	if _, err = dst.Verified(t.Context(), id); !errors.Is(err, ErrIncomplete) {
		t.Fatal("early publication")
	}
	var resumed bytes.Buffer
	if _, err = src.Send(t.Context(), id, missing.Missing, &resumed); err != nil {
		t.Fatal(err)
	}
	p, err = dst.Receive(t.Context(), id, &resumed)
	if err != nil || !p.Complete || p.Sent != 1 || p.Reused != 1 || p.Bytes != 5 {
		t.Fatal("resume", p, err)
	}
	if _, err = src.Send(t.Context(), id, []string{hash([]byte("unknown"))}, &resumed); !errors.Is(err, ErrScope) {
		t.Fatal("unexpected block")
	}
	if _, err = src.Send(t.Context(), id, []string{missing.Missing[0], missing.Missing[0]}, &resumed); !errors.Is(err, ErrScope) {
		t.Fatal("duplicate block")
	}
	writeFile(t, dir, "a.txt", "alpha2")
	next := manifest(t, src, dir, Options{})
	delta, err := src.Delta(next, id)
	if err != nil || len(delta) != 1 {
		t.Fatal(delta, err)
	}
	deltaBody := new(bytes.Buffer)
	if _, err = src.Send(t.Context(), next, delta, deltaBody); err != nil {
		t.Fatal(err)
	}
	if _, err = dst.Receive(t.Context(), next, bytes.NewReader(append(bytes.Clone(deltaBody.Bytes()), 1))); !errors.Is(err, ErrCorrupt) {
		t.Fatal("trailing content")
	}
	if _, err = dst.Verified(t.Context(), next); !errors.Is(err, ErrIncomplete) {
		t.Fatal("invalid frame published")
	}
	if p, err = dst.Receive(t.Context(), next, deltaBody); err != nil || !p.Complete {
		t.Fatal(err)
	}
}

package snapshot

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestPartialDocuments(t *testing.T) {
	scope := NewScope()
	origin := storage(t, scope)
	dest := storage(t, scope)
	batch := NewScope()
	root := t.TempDir()
	var names []string
	for n := 1; n <= 100; n++ {
		name := fmt.Sprintf("doc-%03d.txt", n)
		names = append(names, name)
		writeFile(t, root, name, fmt.Sprintf("独立材料 %d\n", n))
	}
	capture, err := origin.CaptureTree(t.Context(), root, Options{Required: names})
	if err != nil {
		t.Fatal(err)
	}
	m := capture.Manifest
	id := m.ID()
	ids := pieces(m)
	if len(ids) != 100 {
		t.Fatal("expected 100 distinct documents")
	}
	transfer := func(chunks []string, complete bool) {
		t.Helper()
		var packet bytes.Buffer
		if _, err := origin.Send(t.Context(), id, chunks, &packet); err != nil {
			t.Fatal(err)
		}
		p, err := dest.Receive(t.Context(), id, &packet)
		if complete && err != nil || !complete && !errors.Is(err, ErrIncomplete) || p.Complete != complete {
			t.Fatal("unexpected completeness", err)
		}
	}
	run := func(total, computed, reused int) Batch {
		t.Helper()
		result, err := dest.AnalyzeAvailable(t.Context(), batch, id, m, names)
		if err != nil || len(result.Ready) != total || len(result.Waiting) != 100-total || result.Computed != computed || result.Reused != reused {
			t.Fatal(total, err, result.Computed, result.Reused, len(result.Waiting))
		}
		t.Logf("ready=%d waiting=%d computed=%d reused=%d", total, len(result.Waiting), computed, reused)
		return result
	}
	transfer(ids[:60], false)
	first := run(60, 60, 0)
	if _, err := dest.Verified(t.Context(), id); !errors.Is(err, ErrIncomplete) {
		t.Fatal("partial checkout available")
	}
	parent := filepath.Dir(dest.dir)
	dest.Close()
	dest, err = Open(parent, scope)
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	transfer(ids[60:99], false)
	second := run(99, 39, 60)
	if !slices.Equal(second.Waiting, []string{"doc-100.txt"}) || !slices.Equal(second.Ready[:60], first.Ready) {
		t.Fatal("missing path unclear or earlier report changed")
	}
	if _, err = dest.AnalyzeAvailable(t.Context(), batch, id, m, names[:20]); !errors.Is(err, ErrScope) {
		t.Fatal("batch rebound")
	}
	transfer(ids[99:], true)
	final := run(100, 1, 99)
	if !slices.Equal(final.Ready[:99], second.Ready) {
		t.Fatal("work repeated")
	}
	run(100, 0, 100)
	if _, err = dest.Verified(t.Context(), id); err != nil {
		t.Fatal(err)
	}
	file := "document-" + batch + "-" + hash([]byte(names[0])) + ".json"
	if err = os.WriteFile(filepath.Join(dest.dir, file), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = dest.AnalyzeAvailable(t.Context(), batch, id, m, names); !errors.Is(err, ErrCorrupt) {
		t.Fatal("corrupt receipt accepted")
	}
}

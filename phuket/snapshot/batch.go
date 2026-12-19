package snapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path"
	"path/filepath"
	"slices"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
	"github.com/gofrs/flock"
	"superagent.local/demo/pkg/filetools"
)

// A batch is an explicit authorization for *independent*, read-only document
// statistics. It cannot materialize a partial checkout or approve any write.
type Document struct {
	Path   string `json:"path"`
	Input  string `json:"input_sha256"`
	Report string `json:"report"`
	Digest string `json:"report_sha256"`
}
type Batch struct {
	ID       string     `json:"id"`
	Manifest string     `json:"manifest"`
	Expected int        `json:"expected"`
	Ready    []Document `json:"ready"`
	Waiting  []string   `json:"waiting"`
	Reused   int        `json:"reused"`
	Computed int        `json:"computed"`
}

func (s *Store) saveLocal(name string, b []byte) error {
	temp := ".part-" + NewScope()
	f, err := s.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer s.root.Remove(temp)
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = s.root.Link(temp, name); err != nil {
		return err
	}
	return syncDir(s.root, ".")
}
func (s *Store) batchBinding(id, manifest string, names []string) error {
	name := "batch-" + id + ".json"
	want := encode([]any{"filetools.analyze/v1", s.scope, manifest, names})
	b, err := readSmall(s.root, name, MaxManifest)
	if errors.Is(err, os.ErrNotExist) {
		return s.saveLocal(name, want)
	}
	if err != nil {
		return err
	}
	if !bytes.Equal(want, b) {
		return ErrScope
	}
	return nil
}

// AnalyzeAvailable processes only allowlisted, fully verified, small text
// documents. A checked result is an immutable receipt across restarts.
func (s *Store) AnalyzeAvailable(ctx context.Context, batchID, expected string, m Manifest, names []string) (Batch, error) {
	result := Batch{ID: batchID, Manifest: expected, Expected: len(names)}
	if !scopeRE.MatchString(batchID) || m.Scope != s.scope || len(names) == 0 || len(names) > 500 {
		return result, ErrScope
	}
	if err := m.Validate(); err != nil {
		return result, err
	}
	if m.ID() != expected {
		return result, ErrChanged
	}
	if err := checkNames(names); err != nil {
		return result, err
	}
	names = slices.Clone(names)
	slices.Sort(names)
	for _, p := range names {
		f, ok := m.File(p)
		if !ok || f.Binary || f.Size > filetools.MaxAttachment || !task.ValidFile(path.Base(p)) {
			return result, ErrUnsafe
		}
	}
	lockPath := filepath.Join(s.dir, "batch-"+batchID+".lock")
	if info, err := os.Lstat(lockPath); err == nil && !info.Mode().IsRegular() {
		return result, ErrUnsafe
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	lock := flock.New(lockPath)
	if err := lock.Lock(); err != nil {
		return result, err
	}
	defer lock.Close()
	if err := s.batchBinding(batchID, expected, names); err != nil {
		return result, err
	}
	for _, p := range names {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		f, _ := m.File(p)
		name := "document-" + batchID + "-" + hash([]byte(p)) + ".json"
		saved, err := readSmall(s.root, name, 1<<20)
		if err == nil {
			var d Document
			if json.Unmarshal(saved, &d) != nil || !bytes.Equal(encode(d), saved) || d.Input != f.Digest || d.Path != p ||
				d.Report == "" || d.Digest != hash([]byte(d.Report)) {
				return result, ErrCorrupt
			}
			result.Ready = append(result.Ready, d)
			result.Reused++
			continue
		}
		if !errors.Is(err, os.ErrNotExist) {
			return result, err
		}
		raw, err := s.bytes(ctx, f)
		if errors.Is(err, ErrIncomplete) {
			result.Waiting = append(result.Waiting, p)
			continue
		}
		if err != nil {
			return result, err
		}
		report, err := filetools.Analyze(path.Base(p), string(raw))
		if err != nil {
			return result, err
		}
		if task.Sensitive(report) {
			return result, ErrUnsafe
		}
		d := Document{Path: p, Input: f.Digest, Report: report, Digest: hash([]byte(report))}
		if err = s.saveLocal(name, encode(d)); err != nil {
			return result, err
		}
		result.Ready = append(result.Ready, d)
		result.Computed++
	}
	return result, nil
}

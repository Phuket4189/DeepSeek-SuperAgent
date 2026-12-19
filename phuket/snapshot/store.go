package snapshot

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Phuket4189/DeepSeek-SuperAgent/phuket/internal/task"
)

// Store holds immutable content in a single authorization domain. The parent
// is chosen by a trusted local caller; no lookup accepts arbitrary paths.
type Store struct {
	root  *os.Root
	scope string
	dir   string
}

func privateDir(name string) error {
	if !filepath.IsAbs(name) {
		return ErrUnsafe
	}
	if err := os.MkdirAll(name, 0700); err != nil {
		return err
	}
	st, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return ErrUnsafe
	}
	return nil
}
func Open(parent, scope string) (*Store, error) {
	if !scopeRE.MatchString(scope) {
		return nil, ErrScope
	}
	if err := privateDir(parent); err != nil {
		return nil, err
	}
	dir := filepath.Join(parent, scope)
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &Store{root, scope, dir}, nil
}
func (s *Store) Close() error { return s.root.Close() }

func readSmall(r *os.Root, name string, limit int64) ([]byte, error) {
	st, err := r.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, ErrUnsafe
	}
	f, err := r.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !os.SameFile(st, current) || current.Size() != st.Size() {
		return nil, ErrChanged
	}
	b := make([]byte, int(st.Size()))
	if _, err = io.ReadFull(f, b); err != nil {
		return nil, ErrChanged
	}
	var extra [1]byte
	if n, e := f.Read(extra[:]); n != 0 || e != io.EOF {
		return nil, ErrChanged
	}
	return b, nil
}
func objectName(manifest bool, id string) string {
	if manifest {
		return "manifest-" + id + ".json"
	}
	return "block-" + id
}
func (s *Store) read(manifest bool, id string) ([]byte, error) {
	if !digestRE.MatchString(id) {
		return nil, ErrCorrupt
	}
	maxSize := int64(BlockSize)
	if manifest {
		maxSize = MaxManifest
	}
	b, err := readSmall(s.root, objectName(manifest, id), maxSize)
	if err != nil {
		return nil, err
	}
	if hash(b) != id {
		return nil, ErrCorrupt
	}
	return b, nil
}
func (s *Store) contains(manifest bool, id string) (bool, error) {
	_, err := s.read(manifest, id)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Exclusive publication: neither a corrupt local object nor a racing writer
// can be overwritten by the transfer.
func (s *Store) write(manifest bool, id string, data []byte) error {
	if hash(data) != id || (!manifest && (len(data) == 0 || len(data) > BlockSize)) || len(data) > MaxManifest {
		return ErrCorrupt
	}
	if exists, err := s.contains(manifest, id); err != nil || exists {
		return err
	}
	temp := ".part-" + task.ID()
	f, err := s.root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer s.root.Remove(temp)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = s.root.Link(temp, objectName(manifest, id)); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	_, err = s.read(manifest, id)
	return err
}
func (s *Store) manifest(id string) (Manifest, error) {
	var m Manifest
	b, err := s.read(true, id)
	if err != nil {
		return m, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if d.Decode(&m) != nil || m.ID() != id {
		return Manifest{}, ErrCorrupt
	}
	if err = m.Validate(); err != nil {
		return Manifest{}, err
	}
	if m.Scope != s.scope {
		return Manifest{}, ErrScope
	}
	return m, nil
}

func checkBlock(data []byte, binary bool) error {
	if binary {
		// Binary assets require explicit allowlisting at capture. This is
		// a conservative marker check, not a general secret classifier.
		for _, marker := range []string{"PRIVATE KEY-----", "Authorization: Bearer ", "github_pat_", "AKIA"} {
			if bytes.Contains(data, []byte(marker)) {
				return ErrUnsafe
			}
		}
	} else if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 || task.Sensitive(string(data)) {
		return ErrUnsafe
	}
	return nil
}
func (s *Store) stream(ctx context.Context, f File, out io.Writer) error {
	sum := sha256.New()
	var wrote int64
	for _, id := range f.Chunks {
		if err := ctx.Err(); err != nil {
			return err
		}
		b, err := s.read(false, id)
		if errors.Is(err, os.ErrNotExist) {
			return ErrIncomplete
		}
		if err != nil {
			return err
		}
		if int64(len(b)) != min(int64(BlockSize), f.Size-wrote) {
			return ErrCorrupt
		}
		if err = checkBlock(b, f.Binary); err != nil {
			return err
		}
		n, err := out.Write(b)
		if err != nil {
			return err
		}
		if n != len(b) {
			return io.ErrShortWrite
		}
		sum.Write(b)
		wrote += int64(n)
	}
	if wrote != f.Size || hex.EncodeToString(sum.Sum(nil)) != f.Digest {
		return ErrCorrupt
	}
	return nil
}

func (s *Store) verify(ctx context.Context, m Manifest) error {
	if m.Scope != s.scope {
		return ErrScope
	}
	if err := m.Validate(); err != nil {
		return err
	}
	for _, f := range m.Files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.stream(ctx, f, io.Discard); err != nil {
			return err
		}
	}
	return ctx.Err()
}
func (s *Store) publish(ctx context.Context, m Manifest) error {
	if err := s.verify(ctx, m); err != nil {
		return err
	}
	return s.write(true, m.ID(), encode(m))
}
func (s *Store) Verified(ctx context.Context, id string) (Manifest, error) {
	m, err := s.manifest(id)
	if errors.Is(err, os.ErrNotExist) {
		return Manifest{}, ErrIncomplete
	}
	if err != nil {
		return Manifest{}, err
	}
	if err = s.verify(ctx, m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

type Progress struct {
	Manifest string   `json:"manifest"`
	Total    int      `json:"unique_blocks"`
	Reused   int      `json:"already_verified"`
	Sent     int      `json:"sent"`
	Bytes    int64    `json:"payload_bytes"`
	Missing  []string `json:"missing,omitempty"`
	Complete bool     `json:"complete"`
}

func pieces(m Manifest) []string {
	var ids []string
	seen := map[string]bool{}
	for _, f := range m.Files {
		for _, id := range f.Chunks {
			if !seen[id] {
				seen[id] = true
				ids = append(ids, id)
			}
		}
	}
	return ids
}

// Inspect an authenticated manifest without creating a visible version.
func (s *Store) Inspect(ctx context.Context, m Manifest) (Progress, error) {
	p := Progress{}
	if m.Scope != s.scope {
		return p, ErrScope
	}
	if err := m.Validate(); err != nil {
		return p, err
	}
	p.Manifest = m.ID()
	for _, id := range pieces(m) {
		if err := ctx.Err(); err != nil {
			return p, err
		}
		p.Total++
		exists, err := s.contains(false, id)
		if err != nil {
			return p, err
		}
		if exists {
			p.Reused++
		} else {
			p.Missing = append(p.Missing, id)
		}
	}
	if len(p.Missing) == 0 {
		ok, err := s.contains(true, m.ID())
		if err != nil {
			return p, err
		}
		if ok {
			if err = s.verify(ctx, m); err != nil {
				return p, err
			}
			p.Complete = true
		}
	}
	return p, nil
}

// Transfer is the local transport implementation of the receiver-driven
// protocol. A positive limit stops after that many new blocks. A subsequent
// call checks existing data and transmits only missing digests.
func Transfer(ctx context.Context, src, dst *Store, id string, limit int) (Progress, error) {
	if src.scope != dst.scope {
		return Progress{}, ErrScope
	}
	m, err := src.manifest(id)
	if err != nil {
		return Progress{}, err
	}
	p, err := dst.Inspect(ctx, m)
	if err != nil || p.Complete {
		return p, err
	}
	for len(p.Missing) > 0 {
		if limit > 0 && p.Sent >= limit {
			return p, nil
		}
		if err = ctx.Err(); err != nil {
			return p, err
		}
		chunk := p.Missing[0]
		payload, err := src.read(false, chunk)
		if err != nil {
			return p, err
		}
		if err = dst.write(false, chunk, payload); err != nil {
			return p, err
		}
		p.Bytes += int64(len(payload))
		p.Sent++
		p.Missing = p.Missing[1:]
	}
	if err = dst.publish(ctx, m); err != nil {
		return p, err
	}
	p.Complete = true
	return p, nil
}

// Materialize never overlays an existing directory. Tombstones, repository
// metadata and excluded files are not installed into the working copy.
func (s *Store) Materialize(ctx context.Context, id, parent string) (string, error) {
	m, err := s.Verified(ctx, id)
	if err != nil {
		return "", err
	}
	if err = privateDir(parent); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(parent, "work-")
	if err != nil {
		return "", err
	}
	ok := false
	defer func() {
		if !ok {
			_ = os.RemoveAll(dir)
		}
	}()
	r, err := os.OpenRoot(dir)
	if err != nil {
		return "", err
	}
	defer r.Close()
	for _, entry := range m.Files {
		name := filepath.FromSlash(entry.Path)
		if err = r.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return "", err
		}
		mode := os.FileMode(0600)
		if entry.Exec {
			mode = 0700
		}
		f, err := r.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			return "", err
		}
		err = s.stream(ctx, entry, f)
		if err == nil {
			err = f.Sync()
		}
		if err = errors.Join(err, f.Close()); err != nil {
			return "", err
		}
	}
	if err = ctx.Err(); err != nil {
		return "", err
	}
	ok = true
	return dir, nil
}

func compareFiles(a, b File) int { return strings.Compare(a.Path, b.Path) }
func sortFiles(files []File)     { slices.SortFunc(files, compareFiles) }

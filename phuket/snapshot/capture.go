package snapshot

import (
	"context"
	"crypto/sha1" // Git blob compatibility only. Snapshot integrity always uses SHA-256.
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	gohash "hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

func disjoint(a, b string) bool {
	a, ea := filepath.EvalSymlinks(a)
	b, eb := filepath.EvalSymlinks(b)
	if ea != nil || eb != nil {
		return false
	}
	for _, p := range [][2]string{{a, b}, {b, a}} {
		rel, err := filepath.Rel(p[0], p[1])
		if err == nil && (rel == "." || filepath.IsLocal(rel)) {
			return false
		}
	}
	return true
}

func blobHasher(size int64, oidLen int) gohash.Hash {
	var h gohash.Hash = sha256.New()
	if oidLen == 40 {
		h = sha1.New()
	}
	fmt.Fprintf(h, "blob %d%c", size, 0)
	return h
}
func same(st, other os.FileInfo) bool {
	return os.SameFile(st, other) && st.Size() == other.Size() && st.Mode() == other.Mode() && st.ModTime().Equal(other.ModTime())
}

// readFile computes raw Git blob metadata without running a project's clean
// filters. A filtered checkout can conservatively appear modified.
func (s *Store) readFile(ctx context.Context, r *os.Root, p string, st os.FileInfo, asset bool, index gitObject, retain bool) (File, string, error) {
	f := File{Path: p, Size: st.Size(), Exec: st.Mode()&0111 != 0, Binary: asset}
	if runtime.GOOS == "windows" {
		f.Exec = index.mode == "100755"
	}
	if st.Size() < 0 || st.Size() > MaxFile || !asset && st.Size() > BlockSize {
		return f, "", ErrLarge
	}
	local := filepath.FromSlash(p)
	input, err := r.Open(local)
	if err != nil {
		return f, "", err
	}
	defer input.Close()
	current, err := input.Stat()
	if err != nil || !same(st, current) {
		return f, "", ErrChanged
	}
	raw := sha256.New()
	gitHash := blobHasher(st.Size(), len(index.oid))
	buffer := make([]byte, int(min(st.Size(), int64(BlockSize))))
	remaining := st.Size()
	for remaining > 0 {
		if err = ctx.Err(); err != nil {
			return f, "", err
		}
		block := buffer[:min(int64(len(buffer)), remaining)]
		if _, err = io.ReadFull(input, block); err != nil {
			return f, "", ErrChanged
		}
		if err = checkBlock(block, asset); err != nil {
			return f, "", err
		}
		id := hash(block)
		raw.Write(block)
		gitHash.Write(block)
		if retain {
			if err = s.write(false, id, block); err != nil {
				return f, "", err
			}
		}
		f.Chunks = append(f.Chunks, id)
		remaining -= int64(len(block))
	}
	var extra [1]byte
	if n, e := input.Read(extra[:]); n != 0 || e != io.EOF {
		return f, "", ErrChanged
	}
	current, err = r.Lstat(local)
	if err != nil || !same(st, current) {
		return f, "", ErrChanged
	}
	f.Digest = hex.EncodeToString(raw.Sum(nil))
	return f, hex.EncodeToString(gitHash.Sum(nil)), nil
}

func (s *Store) scan(ctx context.Context, dir string, opt Options, retain bool) (Capture, error) {
	var out Capture
	rootInfo, err := os.Lstat(dir)
	if err != nil || !rootInfo.IsDir() || !filepath.IsAbs(dir) || !disjoint(dir, s.dir) {
		return out, ErrUnsafe
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return out, err
	}
	defer r.Close()
	current, err := r.Stat(".")
	if err != nil || !os.SameFile(rootInfo, current) {
		return out, ErrChanged
	}
	repo, err := readGit(ctx, r, dir)
	if err != nil {
		return out, err
	}
	m := Manifest{Version: Format, Scope: s.scope, Files: []File{}}
	if repo != nil {
		m.Base = repo.base
	}
	blocked := map[string]bool{}
	seen := map[string]bool{}
	var total int64
	skip := func(p, reason string) { blocked[p] = true; out.Skipped = append(out.Skipped, Skipped{p, reason}) }
	err = fs.WalkDir(r.FS(), ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if len(m.Files)+len(out.Skipped) > MaxFiles {
			return ErrLarge
		}
		st, e := r.Lstat(filepath.FromSlash(p))
		if e != nil {
			return e
		}
		reason := exclusion(p)
		if repo != nil && repo.skip[p] != "" {
			reason = repo.skip[p]
		}
		if st.Mode()&os.ModeSymlink != 0 || !compatible(rootInfo, st) || !st.IsDir() && !st.Mode().IsRegular() {
			reason = "链接、挂载点或特殊文件"
		}
		if st.IsDir() != d.IsDir() {
			return ErrChanged
		}
		if reason != "" {
			skip(p, reason)
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if _, e = r.Lstat(filepath.Join(filepath.FromSlash(p), ".git")); e == nil {
				skip(p, "嵌套 Git 目录")
				return fs.SkipDir
			} else if !errors.Is(e, os.ErrNotExist) {
				return e
			}
			return nil
		}
		var index gitObject
		if repo != nil {
			var ok bool
			if index, ok = repo.index[p]; !ok && !repo.untracked[p] {
				skip(p, "Git 忽略")
				return nil
			}
		}
		if st.Size() > MaxBytes-total {
			return ErrLarge
		}
		file, oid, e := s.readFile(ctx, r, p, st, slices.Contains(opt.Assets, p), index, retain)
		if errors.Is(e, ErrUnsafe) {
			skip(p, "疑似凭据、二进制或编码不受支持")
			return nil
		}
		if e != nil {
			return e
		}
		m.Files = append(m.Files, file)
		seen[p] = true
		total += file.Size
		c := repo.state(p, oid, file.Exec)
		if c.Work != "" || c.Index != "" {
			m.Changes = append(m.Changes, c)
		}
		return nil
	})
	if err != nil {
		return out, err
	}
	// An excluded or ignored entry is never converted into a deletion.
	if repo != nil {
		names := map[string]bool{}
		for name := range repo.head {
			names[name] = true
		}
		for name := range repo.index {
			names[name] = true
		}
		for name := range names {
			if seen[name] || exclusion(name) != "" || repo.skip[name] != "" {
				continue
			}
			omitted := false
			for parent := name; parent != "."; parent = filepath.ToSlash(filepath.Dir(filepath.FromSlash(parent))) {
				if blocked[parent] {
					omitted = true
					break
				}
			}
			if omitted {
				continue
			}
			if _, err = r.Lstat(filepath.FromSlash(name)); !errors.Is(err, os.ErrNotExist) {
				return out, ErrChanged
			}
			m.Deleted = append(m.Deleted, name)
			m.Changes = append(m.Changes, repo.state(name, "", false))
		}
	}
	sortFiles(m.Files)
	slices.Sort(m.Deleted)
	slices.SortFunc(m.Changes, func(a, b Change) int { return strings.Compare(a.Path, b.Path) })
	out.Manifest = m
	if err = m.Validate(); err != nil {
		return out, err
	}
	if err = m.Require(opt.Required); err != nil {
		return out, err
	}
	return out, nil
}

// CaptureTree requires two matching scans. A changed file set gets one
// bounded retry. No incomplete manifest is exposed to a worker.
func (s *Store) CaptureTree(ctx context.Context, dir string, opt Options) (Capture, error) {
	for _, list := range [][]string{opt.Assets, opt.Required} {
		if err := checkNames(list); err != nil {
			return Capture{}, err
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		first, err := s.scan(ctx, dir, opt, true)
		if errors.Is(err, ErrChanged) || errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return first, err
		}
		second, err := s.scan(ctx, dir, opt, false)
		if errors.Is(err, ErrChanged) || errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return second, err
		}
		if first.Manifest.ID() != second.Manifest.ID() {
			continue
		}
		if err = s.publish(ctx, first.Manifest); err != nil {
			return first, err
		}
		return first, nil
	}
	return Capture{}, ErrChanged
}

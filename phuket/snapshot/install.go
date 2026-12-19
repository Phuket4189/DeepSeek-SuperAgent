package snapshot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func matches(ctx context.Context, r *os.Root, name string, want File) bool {
	if ctx.Err() != nil {
		return false
	}
	info, err := r.Lstat(name)
	if want.Path == "" {
		return errors.Is(err, os.ErrNotExist)
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() != want.Size ||
		runtime.GOOS != "windows" && (info.Mode()&0111 != 0) != want.Exec {
		return false
	}
	f, err := r.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !same(info, st) {
		return false
	}
	sum := sha256.New()
	n, err := io.Copy(sum, io.LimitReader(f, want.Size+1))
	if err != nil || n != want.Size || hex.EncodeToString(sum.Sum(nil)) != want.Digest {
		return false
	}
	again, err := r.Lstat(name)
	return err == nil && same(info, again)
}
func ensureParents(r *os.Root, base os.FileInfo, path string, create bool) error {
	p := "."
	parts := strings.Split(filepath.ToSlash(path), "/")
	for _, name := range parts[:len(parts)-1] {
		p = filepath.Join(p, name)
		st, err := r.Lstat(p)
		if errors.Is(err, os.ErrNotExist) && create {
			if err = r.Mkdir(p, 0700); err != nil {
				return err
			}
			st, err = r.Lstat(p)
		}
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 || !compatible(base, st) {
			return ErrUnsafe
		}
	}
	return nil
}
func sameEntry(r *os.Root, a, b string) bool {
	left, e1 := r.Lstat(a)
	right, e2 := r.Lstat(b)
	return e1 == nil && e2 == nil && left.Mode().IsRegular() && right.Mode().IsRegular() && os.SameFile(left, right)
}
func (s *Store) stage(ctx context.Context, r *os.Root, temp string, next File, mode os.FileMode) error {
	if next.Path == "" {
		return nil
	}
	if runtime.GOOS == "windows" && next.Exec {
		return ErrUnsafe
	}
	if next.Exec {
		mode |= 0100
	} else {
		mode &^= 0111
	}
	f, err := r.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) && matches(ctx, r, temp, next) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = s.stream(ctx, next, f); err == nil && runtime.GOOS != "windows" {
		err = f.Chmod(mode.Perm())
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if !matches(ctx, r, temp, next) {
		return ErrCorrupt
	}
	// Verify hard-link support while the original is still in place.
	probe := temp + "-probe"
	if err = r.Link(temp, probe); err != nil {
		return err
	}
	if err = r.Remove(probe); err != nil {
		return err
	}
	return syncDir(r, filepath.Dir(temp))
}

// Never replace an occupied destination. Move the exact before-image aside,
// verify the moved bytes, then install by exclusive hard link. A missing or
// changed file after an uncertain link attempt cannot be blindly rewritten.
func (t *Target) install(ctx context.Context, r *os.Root, j *journal, folder, rel string, old, next File) error {
	if exclusion(rel) != "" || old.Path == "" && next.Path == "" {
		return ErrUnsafe
	}
	path := filepath.FromSlash(rel)
	if err := ensureParents(r, t.dirInfo, path, old.Path == ""); err != nil {
		return err
	}
	temp := filepath.Join(folder, fmt.Sprintf("new-%d", j.Completed))
	backup := filepath.Join(folder, fmt.Sprintf("old-%d", j.Completed))
	if j.Phase == "" {
		if !matches(ctx, r, path, old) {
			return ErrChanged
		}
		mode := os.FileMode(0600)
		if old.Path != "" {
			st, err := r.Lstat(path)
			if err != nil || !compatible(t.dirInfo, st) {
				return ErrUnsafe
			}
			mode = st.Mode().Perm()
		}
		if err := t.store.stage(ctx, r, temp, next, mode); err != nil {
			return err
		}
		j.Phase = "staged"
		if err := t.save(j); err != nil {
			return err
		}
		if err := t.stopAt(j, j.Phase); err != nil {
			return err
		}
	}
	if j.Phase == "staged" {
		if old.Path != "" {
			if _, err := r.Lstat(backup); errors.Is(err, os.ErrNotExist) {
				if !matches(ctx, r, path, old) {
					return ErrChanged
				}
				if err = r.Rename(path, backup); err != nil {
					return err
				}
			} else if err != nil {
				return err
			}
			if !matches(ctx, r, backup, old) {
				// A user edited the original immediately before the move.
				// Preserve the latest inode, without replacing a new file.
				if st, e := r.Lstat(backup); e == nil && st.Mode().IsRegular() {
					if e = r.Link(backup, path); e == nil {
						_ = r.Remove(backup)
					}
				}
				return ErrChanged
			}
			if err := syncDir(r, folder); err != nil {
				return err
			}
			if err := syncDir(r, filepath.Dir(path)); err != nil {
				return err
			}
		}
		if !matches(ctx, r, path, File{}) {
			return ErrChanged
		}
		j.Phase = "moved"
		if err := t.save(j); err != nil {
			return err
		}
		if err := t.stopAt(j, j.Phase); err != nil {
			return err
		}
	}
	if old.Path != "" && !matches(ctx, r, backup, old) {
		return ErrChanged
	}
	if j.Phase == "moved" {
		if !matches(ctx, r, path, File{}) {
			return ErrChanged
		}
		if next.Path == "" {
			return nil
		}
		if !matches(ctx, r, temp, next) {
			return ErrCorrupt
		}
		j.Phase = "publishing"
		if err := t.save(j); err != nil {
			return err
		}
		if err := t.stopAt(j, j.Phase); err != nil {
			return err
		}
		if err := r.Link(temp, path); err != nil {
			if errors.Is(err, os.ErrExist) {
				return ErrChanged
			}
			// Even rollback may not replace a file created in the meantime.
			if old.Path != "" && matches(ctx, r, backup, old) {
				_ = r.Link(backup, path)
			}
			return ErrUncertain
		}
		if err := syncDir(r, filepath.Dir(path)); err != nil {
			return err
		}
		if err := t.stopAt(j, "linked"); err != nil {
			return err
		}
	}
	if j.Phase == "publishing" {
		if !sameEntry(r, temp, path) || !matches(ctx, r, path, next) {
			return ErrUncertain
		}
		j.Phase = "verified"
		if err := t.save(j); err != nil {
			return err
		}
	}
	if j.Phase != "verified" {
		return ErrUncertain
	}
	if _, err := r.Lstat(temp); err == nil {
		if !sameEntry(r, temp, path) {
			return ErrChanged
		}
		if err = r.Remove(temp); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !matches(ctx, r, path, next) {
		return ErrChanged
	}
	return nil
}

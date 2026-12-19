package snapshot

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
)

// Delivery is an explicit task at the target. The executor never selects the
// target directory, the task's origin, the writable set or the verification suite.
type Delivery struct {
	ID       string   `json:"task"`
	Origin   string   `json:"origin"` // requested or discovered
	Auto     bool     `json:"allow_automatic_merge"`
	Start    string   `json:"dispatched_manifest"`
	Writable []string `json:"writable"`
	Options  Options  `json:"inputs"`
}

func (d Delivery) validate() error {
	if !scopeRE.MatchString(d.ID) || !digestRE.MatchString(d.Start) || d.Origin != "requested" && d.Origin != "discovered" || len(d.Writable) == 0 || len(d.Writable) > MaxFiles {
		return ErrScope
	}
	for _, paths := range [][]string{d.Writable, d.Options.Assets, d.Options.Required} {
		if err := checkNames(paths); err != nil {
			return err
		}
	}
	return nil
}

type Conflict struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}
type Edit struct {
	Path string `json:"path"`
	Kind string `json:"kind"`
}
type Plan struct {
	Start     string     `json:"start"`
	Local     string     `json:"latest"`
	Remote    string     `json:"returned"`
	Candidate string     `json:"candidate,omitempty"`
	Edits     []Edit     `json:"edits"`
	Conflicts []Conflict `json:"conflicts"`
}

// CaptureAgainst records real deletions in a working copy without a Git
// index. An excluded, unreadable or hidden input can never be turned into
// an instruction to delete a tracked source file.
func (s *Store) CaptureAgainst(ctx context.Context, baseline, dir string, opt Options) (Capture, error) {
	base, err := s.Verified(ctx, baseline)
	if err != nil {
		return Capture{}, err
	}
	out, err := s.CaptureTree(ctx, dir, opt)
	if err != nil {
		return out, err
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return out, err
	}
	defer r.Close()
	deleted := make(map[string]bool)
	for _, p := range out.Manifest.Deleted {
		deleted[p] = true
	}
	for _, f := range base.Files {
		if _, ok := out.Manifest.File(f.Path); ok || deleted[f.Path] {
			continue
		}
		if slices.ContainsFunc(out.Skipped, func(v Skipped) bool { return f.Path == v.Path || strings.HasPrefix(f.Path, v.Path+"/") }) {
			return out, ErrIncomplete
		}
		if _, err = r.Lstat(filepath.FromSlash(f.Path)); !errors.Is(err, os.ErrNotExist) {
			return out, ErrChanged
		}
		out.Manifest.Deleted = append(out.Manifest.Deleted, f.Path)
	}
	slices.Sort(out.Manifest.Deleted)
	if err = s.publish(ctx, out.Manifest); err != nil {
		return out, err
	}
	return out, nil
}

func sameFile(a, b File) bool {
	return a.Path == b.Path && a.Exec == b.Exec && a.Size == b.Size && a.Digest == b.Digest && a.Binary == b.Binary
}
func mentioned(m Manifest, p string) bool { _, ok := slices.BinarySearch(m.Deleted, p); return ok }
func uniqueNames(sets ...Manifest) []string {
	seen := map[string]bool{}
	var paths []string
	for _, m := range sets {
		for _, f := range m.Files {
			if !seen[f.Path] {
				seen[f.Path] = true
				paths = append(paths, f.Path)
			}
		}
	}
	slices.Sort(paths)
	return paths
}
func (s *Store) bytes(ctx context.Context, f File) ([]byte, error) {
	if f.Path == "" || f.Size > BlockSize {
		return nil, ErrLarge
	}
	var b bytes.Buffer
	if err := s.stream(ctx, f, &b); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
func (s *Store) mergeText(ctx context.Context, base, left, right File) (File, bool, error) {
	if base.Path == "" || left.Path == "" || right.Path == "" || base.Binary || left.Binary || right.Binary {
		return File{}, false, nil
	}
	tmp, err := os.MkdirTemp(s.dir, ".merge-")
	if err != nil {
		return File{}, false, err
	}
	defer os.RemoveAll(tmp)
	for name, f := range map[string]File{"base": base, "latest": left, "returned": right} {
		data, err := s.bytes(ctx, f)
		if err != nil {
			return File{}, false, err
		}
		if err = os.WriteFile(filepath.Join(tmp, name), data, 0600); err != nil {
			return File{}, false, err
		}
	}
	// Always print to stdout, never merge into a user path. Conflict markers
	// remain in process memory only and are never delivered as a candidate.
	data, err := git(ctx, tmp, "merge-file", "-p", "-q", "latest", "base", "returned")
	if err != nil {
		var e *exec.ExitError
		if errors.As(err, &e) && e.ExitCode() > 0 && e.ExitCode() < 128 {
			return File{}, false, nil
		}
		return File{}, false, err
	}
	if len(data) > BlockSize || checkBlock(data, false) != nil {
		return File{}, false, ErrUnsafe
	}
	f := File{Path: base.Path, Digest: hash(data), Size: int64(len(data)), Exec: left.Exec}
	if right.Exec != base.Exec {
		f.Exec = right.Exec
	}
	if len(data) > 0 {
		f.Chunks = []string{f.Digest}
		if err = s.write(false, f.Digest, data); err != nil {
			return File{}, false, err
		}
	}
	return f, true, nil
}

// propose never touches a user's working tree. A conflict on any path holds
// the whole candidate. All three input manifests remain independently usable.
func (s *Store) propose(ctx context.Context, d Delivery, localID, remoteID string) (Plan, error) {
	p := Plan{Start: d.Start, Local: localID, Remote: remoteID}
	if err := d.validate(); err != nil {
		return p, err
	}
	start, err := s.Verified(ctx, d.Start)
	if err != nil {
		return p, err
	}
	local, err := s.Verified(ctx, localID)
	if err != nil {
		return p, err
	}
	remote, err := s.Verified(ctx, remoteID)
	if err != nil {
		return p, err
	}
	if start.Base != local.Base {
		return p, ErrChanged
	}
	if err = start.Require(d.Options.Required); err != nil {
		return p, err
	}
	writable := map[string]bool{}
	for _, name := range d.Writable {
		writable[name] = true
	}
	names := uniqueNames(start, local, remote)
	if err = checkNames(names); err != nil {
		p.Conflicts = append(p.Conflicts, Conflict{Reason: "路径在目标系统上重名或类型冲突"})
		return p, nil
	}
	final := Manifest{Version: Format, Scope: s.scope, Base: local.Base, Files: []File{}}
	for _, path := range names {
		a, had := start.File(path)
		l, hasLocal := local.File(path)
		r, hasRemote := remote.File(path)
		if had && (!hasLocal && !mentioned(local, path) || !hasRemote && !mentioned(remote, path)) {
			return p, ErrIncomplete
		}
		if !sameFile(a, r) && !writable[path] {
			return p, ErrScope
		}
		if hasRemote && r.Binary != slices.Contains(d.Options.Assets, path) {
			return p, ErrScope
		}
		merged := l
		action := "replace"
		switch {
		case sameFile(r, a), sameFile(r, l): // keep the latest user version
		case sameFile(l, a):
			merged = r
		case !had:
			p.Conflicts = append(p.Conflicts, Conflict{path, "两端新增了不同内容"})
		case !hasLocal || !hasRemote:
			p.Conflicts = append(p.Conflicts, Conflict{path, "删除与修改冲突"})
		case a.Binary || l.Binary || r.Binary:
			p.Conflicts = append(p.Conflicts, Conflict{path, "二进制文件双改"})
		default:
			combined, ok, err := s.mergeText(ctx, a, l, r)
			if err != nil {
				return p, err
			}
			if ok {
				merged = combined
				action = "merge"
			} else {
				p.Conflicts = append(p.Conflicts, Conflict{path, "文本修改重叠"})
			}
		}
		if merged.Path != "" {
			final.Files = append(final.Files, merged)
		} else if had {
			final.Deleted = append(final.Deleted, path)
		}
		if !sameFile(merged, l) {
			if !hasLocal {
				action = "add"
			} else if merged.Path == "" {
				action = "delete"
			}
			p.Edits = append(p.Edits, Edit{path, action})
		}
	}
	if len(p.Conflicts) > 0 {
		return p, nil
	}
	if err = final.Require(d.Options.Required); err != nil {
		return p, err
	}
	if err = s.publish(ctx, final); err != nil {
		return p, err
	}
	p.Candidate = final.ID()
	return p, nil
}

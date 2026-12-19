package snapshot

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type gitObject struct{ mode, oid string }
type repo struct {
	base        string
	head, index map[string]gitObject
	untracked   map[string]bool
	skip        map[string]string
}
type bounded struct{ bytes.Buffer }

func (b *bounded) Write(p []byte) (int, error) {
	if b.Len()+len(p) > MaxManifest {
		return 0, ErrLarge
	}
	return b.Buffer.Write(p)
}

// Commands and flags are chosen by local code. Never run scripts, filters,
// submodule updates, fetches or test commands supplied by another endpoint.
func git(ctx context.Context, dir string, args ...string) ([]byte, error) {
	prefix := []string{"--no-pager", "--no-optional-locks",
		"-c", "core.fsmonitor=false", "-c", "core.untrackedCache=false",
		"-c", "core.hooksPath=" + os.DevNull, "-c", "submodule.recurse=false", "-c", "protocol.allow=never"}
	cmd := exec.CommandContext(ctx, "git", append(prefix, args...)...)
	cmd.Dir = dir
	for _, v := range os.Environ() {
		name := strings.ToUpper(strings.SplitN(v, "=", 2)[0])
		switch name {
		case "PATH", "HOME", "USERPROFILE", "SYSTEMROOT", "WINDIR", "TEMP", "TMP", "TMPDIR", "LANG", "LC_CTYPE":
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_TERMINAL_PROMPT=0", "GIT_NO_LAZY_FETCH=1", "GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_LFS_SKIP_SMUDGE=1", "GIT_OPTIONAL_LOCKS=0", "LC_ALL=C")
	var b bounded
	cmd.Stdout = &b
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}
func nulRecords(raw []byte, fn func(string) error) error {
	for len(raw) > 0 {
		i := bytes.IndexByte(raw, 0)
		if i < 1 {
			return ErrCorrupt
		}
		if err := fn(string(raw[:i])); err != nil {
			return err
		}
		raw = raw[i+1:]
	}
	return nil
}
func readGit(ctx context.Context, r *os.Root, dir string) (*repo, error) {
	dot, err := r.Lstat(".git")
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || dot.Mode()&os.ModeSymlink != 0 || !(dot.IsDir() || dot.Mode().IsRegular()) {
		return nil, ErrUnsafe
	}
	top, err := git(ctx, dir, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, errors.New("无法确认 Git 工作区，已停止捕获")
	}
	actual, err := os.Stat(filepath.FromSlash(strings.TrimRight(string(top), "\r\n")))
	st, e := os.Stat(dir)
	if err != nil || e != nil || !os.SameFile(actual, st) {
		return nil, ErrUnsafe
	}
	g := &repo{head: map[string]gitObject{}, index: map[string]gitObject{}, untracked: map[string]bool{}, skip: map[string]string{}}
	head, err := git(ctx, dir, "rev-parse", "--verify", "HEAD^{commit}")
	if err != nil {
		ref, err := git(ctx, dir, "symbolic-ref", "-q", "HEAD")
		if err != nil || !strings.HasPrefix(string(ref), "refs/heads/") {
			return nil, ErrCorrupt
		}
		_, err = git(ctx, dir, "show-ref", "--verify", "--quiet", strings.TrimSpace(string(ref)))
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return nil, ErrCorrupt
		}
	} else {
		g.base = strings.TrimSpace(string(head))
		if !gitRE.MatchString(g.base) {
			return nil, ErrCorrupt
		}
		raw, err := git(ctx, dir, "ls-tree", "--full-tree", "-rz", g.base)
		if err != nil {
			return nil, err
		}
		if err = nulRecords(raw, func(line string) error {
			meta, p, ok := strings.Cut(line, "\t")
			parts := strings.Fields(meta)
			if !ok || len(parts) != 3 || !gitRE.MatchString(parts[2]) {
				return ErrCorrupt
			}
			g.head[p] = gitObject{parts[0], parts[2]}
			if parts[1] != "blob" || parts[0] == "120000" {
				g.skip[p] = "子模块或仓库链接"
			}
			return nil
		}); err != nil {
			return nil, err
		}
	}
	raw, err := git(ctx, dir, "ls-files", "--cached", "--stage", "-t", "-z")
	if err != nil {
		return nil, err
	}
	if err = nulRecords(raw, func(line string) error {
		meta, p, ok := strings.Cut(line, "\t")
		parts := strings.Fields(meta)
		if !ok || len(parts) != 4 || !gitRE.MatchString(parts[2]) {
			return ErrCorrupt
		}
		if parts[3] != "0" {
			return errors.New("Git 索引尚有未解决的冲突")
		}
		g.index[p] = gitObject{parts[1], parts[2]}
		if parts[0] == "S" || parts[1] != "100644" && parts[1] != "100755" {
			g.skip[p] = "稀疏检出、链接或子模块"
		}
		return nil
	}); err != nil {
		return nil, err
	}
	raw, err = git(ctx, dir, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return nil, err
	}
	if err = nulRecords(raw, func(p string) error {
		if strings.HasSuffix(p, "/") {
			g.skip[strings.TrimSuffix(p, "/")] = "嵌套仓库"
		} else {
			g.untracked[p] = true
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if len(g.index)+len(g.untracked) > MaxFiles {
		return nil, ErrLarge
	}
	return g, nil
}
func (g *repo) state(p, workOID string, exec bool) Change {
	c := Change{Path: p}
	if g == nil {
		return c
	}
	base, tracked := g.head[p]
	index, staged := g.index[p]
	switch {
	case tracked && !staged:
		c.Index = "deleted"
	case !tracked && staged:
		c.Index = "added"
	case tracked && index != base:
		c.Index = "modified"
	}
	switch {
	case workOID == "" && staged:
		c.Work = "deleted"
	case workOID != "" && !staged:
		c.Work = "untracked"
	case workOID != "" && (workOID != index.oid || exec != (index.mode == "100755")):
		c.Work = "modified"
	}
	if c.Index != "" || c.Work != "" {
		c.IndexObject = index.oid
	}
	return c
}

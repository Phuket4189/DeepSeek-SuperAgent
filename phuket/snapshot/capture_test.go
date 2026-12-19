package snapshot

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func writeFile(t *testing.T, dir, name, data string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(name))
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}
func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}
func runGit(t *testing.T, d string, cmd ...string) []byte {
	t.Helper()
	out, err := git(t.Context(), d, cmd...)
	if err != nil {
		t.Fatal(cmd, err)
	}
	return out
}
func commitFixture(t *testing.T, d string) {
	t.Helper()
	runGit(t, d, "init", "-q")
	runGit(t, d, "add", "--all")
	runGit(t, d, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-qm", "fixture")
}
func TestDirtyGitWithoutIndexChanges(t *testing.T) {
	d := t.TempDir()
	s := storage(t, NewScope())
	for _, p := range []string{"main.txt", "deleted", "staged-delete", "stay.txt", "credentials.json", "unsafe.txt", "new-index.txt", "普通 文件.md"} {
		writeFile(t, d, p, "initial\n")
	}
	commitFixture(t, d)
	writeFile(t, d, "main.txt", "staged\n")
	writeFile(t, d, "new-index.txt", "now staged\n")
	writeFile(t, d, "add.md", "staged addition\n")
	runGit(t, d, "add", "main.txt", "new-index.txt", "add.md")
	runGit(t, d, "rm", "-q", "staged-delete")
	if err := os.Remove(filepath.Join(d, "deleted")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, d, "main.txt", "latest unsaved-to-git content\n")
	writeFile(t, d, "untracked.txt", "new")
	writeFile(t, d, ".gitignore", "ignored.txt\n")
	writeFile(t, d, "ignored.txt", "ignore")
	writeFile(t, d, ".env", "x")
	writeFile(t, d, "unsafe.txt", "password=fixture")
	writeFile(t, d, "build/products/test.tmp", "x")
	index := readFile(t, d, ".git/index")
	result, err := s.CaptureTree(t.Context(), d, Options{Required: []string{"main.txt", "untracked.txt"}})
	if err != nil {
		t.Fatal(err)
	}
	m := result.Manifest
	if m.Base == "" || !slices.Equal(m.Deleted, []string{"deleted", "staged-delete"}) {
		t.Fatalf("missing git metadata %+v", m)
	}
	changes := map[string]Change{}
	for _, c := range m.Changes {
		changes[c.Path] = c
	}
	for name, want := range map[string][2]string{
		"main.txt": {"modified", "modified"}, "add.md": {"added", ""}, "new-index.txt": {"modified", ""},
		"stay.txt": {"", ""}, "deleted": {"", "deleted"}, "staged-delete": {"deleted", ""},
		"untracked.txt": {"", "untracked"},
	} {
		c := changes[name]
		if c.Index != want[0] || c.Work != want[1] {
			t.Errorf("incorrect Git status for %q: %+v", name, c)
		}
	}
	if changes["main.txt"].IndexObject == "" {
		t.Fatal("missing staged identity")
	}
	jsonBody := encode(m)
	for _, bad := range []string{"unsafe.txt", "credentials.json", ".env", "ignored.txt", "test.tmp", "password=fixture"} {
		if bytes.Contains(jsonBody, []byte(bad)) {
			t.Fatal("leaked name", bad)
		}
	}
	if index != readFile(t, d, ".git/index") {
		t.Fatal("index changed during capture")
	}
	if _, err = os.Stat(filepath.Join(s.dir, objectName(false, hash([]byte("password=fixture"))))); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("credential retained")
	}
	writeFile(t, d, "main.txt", "new edit after dispatch")
	p, err := s.Materialize(t.Context(), m.ID(), filepath.Join(t.TempDir(), "isolated"))
	if err != nil {
		t.Fatal(err)
	}
	if readFile(t, p, "main.txt") != "latest unsaved-to-git content\n" || readFile(t, p, "untracked.txt") != "new" {
		t.Fatal("working version missing")
	}
	if _, err = os.Lstat(filepath.Join(p, ".git")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("copied repository metadata")
	}
	if index != readFile(t, d, ".git/index") || readFile(t, d, "main.txt") != "new edit after dispatch" {
		t.Fatal("origin overwritten")
	}
	if _, err = s.CaptureTree(t.Context(), d, Options{Required: []string{"unsafe.txt"}}); !errors.Is(err, ErrIncomplete) {
		t.Fatal(err)
	}
}
func TestUnbornAndNonGit(t *testing.T) {
	s := storage(t, NewScope())
	d := t.TempDir()
	writeFile(t, d, "raw.bin", "a\x00b")
	writeFile(t, d, "ordinary.txt", "hello")
	writeFile(t, d, "private/remote.key", "nothing")
	writeFile(t, d, "script.sh", "hello")
	if err := os.Chmod(filepath.Join(d, "script.sh"), 0700); err != nil {
		t.Fatal(err)
	}
	_ = os.Symlink(filepath.Join(d, "ordinary.txt"), filepath.Join(d, "shortcut"))
	_ = os.Symlink(t.TempDir(), filepath.Join(d, "outside"))
	result, err := s.CaptureTree(t.Context(), d, Options{})
	if err != nil || len(result.Manifest.Files) != 2 {
		t.Fatal("unsupported link or binary included", err)
	}
	f, _ := result.Manifest.File("script.sh")
	if runtime.GOOS != "windows" && !f.Exec {
		t.Fatal("executable bit")
	}
	runGit(t, d, "init", "-q")
	runGit(t, d, "add", "ordinary.txt")
	got, err := s.CaptureTree(t.Context(), d, Options{Assets: []string{"raw.bin"}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(got.Manifest.Changes, func(c Change) bool { return c.Path == "ordinary.txt" && c.Index == "added" }) {
		t.Fatal("new repo")
	}
	if asset, ok := got.Manifest.File("raw.bin"); !ok || !asset.Binary {
		t.Fatal("missing binary")
	}
}
func TestNoRecursiveCapture(t *testing.T) {
	d := t.TempDir()
	s, err := Open(filepath.Join(d, "objects"), NewScope())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err = s.CaptureTree(t.Context(), d, Options{}); !errors.Is(err, ErrUnsafe) {
		t.Fatal("object store in input")
	}
	d = t.TempDir()
	writeFile(t, d, "large", strings.Repeat("n", BlockSize+1))
	if _, err = s.CaptureTree(t.Context(), d, Options{}); !errors.Is(err, ErrLarge) {
		t.Fatal("large text file")
	}
}

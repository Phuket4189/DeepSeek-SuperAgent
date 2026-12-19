package snapshot

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func manifest(t *testing.T, s *Store, d string, o Options) string {
	t.Helper()
	c, err := s.CaptureTree(t.Context(), d, o)
	if err != nil {
		t.Fatal(err)
	}
	return c.Manifest.ID()
}
func after(t *testing.T, s *Store, start, dir string, opt Options) string {
	t.Helper()
	v, err := s.CaptureAgainst(t.Context(), start, dir, opt)
	if err != nil {
		t.Fatal(err)
	}
	return v.Manifest.ID()
}
func working(t *testing.T, s *Store, id string) string {
	t.Helper()
	p, err := s.Materialize(t.Context(), id, filepath.Join(t.TempDir(), "copies"))
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func TestThreeWayMerge(t *testing.T) {
	for _, tc := range []struct {
		name, base, local, remote, want string
		conflict                        bool
	}{
		{"remote only", "old", "old", "new", "new", false},
		{"user only", "old", "new", "old", "new", false},
		{"equal changes", "old", "new", "new", "new", false},
		{"disjoint", "a\nb\nc\nd\n", "A\nb\nc\nd\n", "a\nb\nc\nD\n", "A\nb\nc\nD\n", false},
		{"overlap", "a\nb\n", "A\nb\n", "B\nb\n", "", true},
		{"binary", "\x00a", "\x00b", "\x00c", "", true},
		{"delete edited", "abc", "abc++", "", "", true},
		{"user deleted", "abc", "", "abc++", "", true},
		{"two additions", "", "abc", "def", "", true},
		{"new", "", "", "new", "new", false},
		{"remove", "old", "old", "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := storage(t, NewScope())
			dir := t.TempDir()
			opt := Options{}
			if tc.name == "binary" {
				opt.Assets = []string{"item"}
			}
			if tc.base != "" {
				writeFile(t, dir, "item", tc.base)
			}
			start := manifest(t, s, dir, opt)
			r := working(t, s, start)
			for d, data := range map[string]string{dir: tc.local, r: tc.remote} {
				if data != "" {
					writeFile(t, d, "item", data)
				} else if tc.base != "" {
					if err := os.Remove(filepath.Join(d, "item")); err != nil {
						t.Fatal(err)
					}
				}
			}
			local, remote := after(t, s, start, dir, opt), after(t, s, start, r, opt)
			d := Delivery{ID: NewScope(), Origin: "requested", Start: start, Writable: []string{"item"}, Options: opt}
			plan, err := s.propose(t.Context(), d, local, remote)
			if err != nil {
				t.Fatal(err)
			}
			if tc.conflict {
				if len(plan.Conflicts) != 1 || plan.Candidate != "" {
					t.Fatal("conflict not held")
				}
			} else {
				if len(plan.Conflicts) != 0 {
					t.Fatal(plan.Conflicts)
				}
				final := working(t, s, plan.Candidate)
				if tc.want != "" {
					if v := readFile(t, final, "item"); v != tc.want {
						t.Fatalf("got %q", v)
					}
				} else if _, err = os.Lstat(filepath.Join(final, "item")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("unexpected file")
				}
			}
			if tc.local != "" && readFile(t, dir, "item") != tc.local {
				t.Fatal("candidate edited original")
			}
		})
	}
}
func TestOmissionNotDeletion(t *testing.T) {
	s := storage(t, NewScope())
	dir := t.TempDir()
	writeFile(t, dir, "file.txt", "ordinary source")
	start := manifest(t, s, dir, Options{})
	remote := working(t, s, start)
	writeFile(t, remote, "file.txt", "password=synthetic")
	if _, err := s.CaptureAgainst(t.Context(), start, remote, Options{}); !errors.Is(err, ErrIncomplete) {
		t.Fatal("exclusion as deletion", err)
	}
	v := manifest(t, s, remote, Options{})
	delivery := Delivery{ID: NewScope(), Origin: "requested", Start: start, Writable: []string{"file.txt"}}
	if _, err := s.propose(t.Context(), delivery, start, v); !errors.Is(err, ErrIncomplete) {
		t.Fatal("implicitly deleted file", err)
	}
	writeFile(t, remote, "file.txt", "ordinary source")
	writeFile(t, remote, "outside.md", "unauthorized scope")
	v = after(t, s, start, remote, Options{})
	if _, err := s.propose(t.Context(), delivery, start, v); !errors.Is(err, ErrScope) {
		t.Fatal("out of scope addition")
	}
}

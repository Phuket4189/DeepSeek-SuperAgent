package snapshot

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestPathsStayDistinctEverywhere(t *testing.T) {
	for _, paths := range [][]string{
		{"../travel.txt"}, {"/absolute"}, {"C:/temp.txt"}, {`x\y`}, {"source:stream"},
		{"aux.txt"}, {"a/CON"}, {"x/lpt2.md"}, {"file."}, {"file "}, {"dir//x"},
		{"work/\u202eexe.txt"}, {"café/a", "cafe\u0301/b"}, {"A", "a"}, {"Dir/one", "dir/two"},
		{"base/file", "base"}, {"base", "base/file"}, {"a", "a"},
		{"config/.env.production"}, {"id_ed25519"}, {"ios/app.p12"}, {"foo/credentials.json"},
		{"b/.ssh/key"}, {"build/output"}, {"a.sqlite-wal"}, {".git/hooks/start"},
	} {
		if checkNames(paths) == nil {
			t.Errorf("accepted %q", paths)
		}
	}
	if err := checkNames([]string{"src/结算.go", "src/订单.go", "spec/工作 1.md", ".gitignore"}); err != nil {
		t.Fatal(err)
	}
}
func tiny() Manifest {
	return Manifest{Version: Format, Scope: NewScope(), Files: []File{{Path: "a", Digest: hash([]byte("a")), Size: 1, Chunks: []string{hash([]byte("a"))}}}}
}
func TestManifestConsistency(t *testing.T) {
	original := tiny()
	if err := original.Validate(); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(original.Require([]string{"missing"}), ErrIncomplete) {
		t.Fatal("missing required input")
	}
	for _, edit := range []func(*Manifest){
		func(m *Manifest) { m.Version++ }, func(m *Manifest) { m.Scope = "other" },
		func(m *Manifest) { m.Files[0].Size = -1 }, func(m *Manifest) { m.Files[0].Size = 2 * BlockSize },
		func(m *Manifest) { m.Files[0].Chunks = []string{"not a digest"} },
		func(m *Manifest) { m.Files[0].Digest = "../unsafe" },
		func(m *Manifest) { m.Files[0].Path = ".." },
		func(m *Manifest) { m.Deleted = []string{"a"} },
		func(m *Manifest) { m.Changes = []Change{{Path: "a", Index: "execute"}} },
		func(m *Manifest) { m.Changes = []Change{{Path: "other", Index: "modified"}} },
	} {
		m := tiny()
		edit(&m)
		if m.Validate() == nil {
			t.Fatal("invalid manifest accepted")
		}
	}
	local := Capture{Manifest: original, Skipped: []Skipped{{".env", "local"}}}
	public, _ := json.Marshal(local)
	if strings.Contains(string(public), ".env") {
		t.Fatal("exclusions disclosed")
	}
	var copy Capture
	if err := json.Unmarshal(public, &copy); err != nil || copy.Manifest.ID() != original.ID() {
		t.Fatal("unstable manifest")
	}
}

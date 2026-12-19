package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSnapshotAndFileBoundary(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "统计 文件.csv")
	data := "\ufeffa,b\r\n1,2\r\n"
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	req, err := submission([]string{"--file", path, "--pause"})
	if err != nil || req.Body != data || req.Name != "统计 文件.csv" || !req.Paused || req.Model || req.Mode != "analyze" {
		t.Fatalf("unexpected submission %+v %v", req, err)
	}
	if err := os.WriteFile(path, []byte("other"), 0600); err != nil || req.Body != data {
		t.Fatal("snapshot did not retain bytes")
	}
	link := filepath.Join(dir, "link.csv")
	if os.Symlink(path, link) == nil {
		if _, err = submission([]string{"--file", link}); err == nil {
			t.Fatal("followed link")
		}
	}
	for _, s := range []string{"a\x00b", "\xff", strings.Repeat("A", 192*1024+1)} {
		if err := os.WriteFile(path, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err = submission([]string{"--file", path}); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	if _, err = submission([]string{"--mode", "compose", "--goal", "起草"}); err == nil {
		t.Fatal("model not requested")
	}
}

func TestRejectAmbiguousControlAndConfiguration(t *testing.T) {
	t.Setenv("PHUKET_HOME", t.TempDir())
	for _, args := range [][]string{{"stop", "other"}, {"act", "id", "-1", "cancel"}, {"show"}, {"events"}, {"serve", "--port", "65536"}} {
		if run(args) == nil {
			t.Fatalf("accepted %v", args)
		}
	}
	for _, key := range []string{"PHUKET_BASE_URL", "PHUKET_MODEL", "PHUKET_API_KEY"} {
		t.Setenv(key, "")
	}
	if model, err := connector(nil); err != nil || model != nil {
		t.Fatal("offline must need no configuration")
	}
	t.Setenv("PHUKET_BASE_URL", "https://fixture.invalid/v1")
	if _, err := connector(nil); err == nil {
		t.Fatal("partial configuration")
	}
	t.Setenv("PHUKET_MODEL", "fixture")
	t.Setenv("PHUKET_API_KEY", "fixture-credential")
	if m, err := connector(nil); err != nil || m == nil || os.Getenv("PHUKET_API_KEY") != "" {
		t.Fatal("credential inherited")
	}
	for _, test := range []struct {
		body string
		ok   bool
	}{{"fixture-credential\n", true}, {"", false}, {"x\ny", false}, {strings.Repeat("k", 8193), false}} {
		m, err := connector(strings.NewReader(test.body))
		if (err == nil) != test.ok || (m != nil && strings.Contains(m.Identity(), "fixture-credential")) {
			t.Fatal("credential stream validation")
		}
	}
	t.Setenv("PHUKET_API_KEY", "other-fixture")
	if _, err := connector(strings.NewReader("one")); err == nil {
		t.Fatal("ambiguous credential")
	}
}

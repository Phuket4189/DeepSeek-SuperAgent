package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFolderStableFilesRetryRedactionAndNoWrites(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "inbox")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "季度数据.csv")
	body := "用户,金额,internal phone\n朱小红,10,12345678\n李同学,21,12345679\n"
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	var calls []Object
	send := func(o Object) bool { calls = append(calls, o); return len(calls) > 1 }
	snapshot, ready := scanInbox(base, nil, send)
	if !ready || len(calls) > 0 {
		t.Fatal("must wait until stable")
	}
	snapshot, _ = scanInbox(base, snapshot, send)
	snapshot, _ = scanInbox(base, snapshot, send)
	snapshot, _ = scanInbox(base, snapshot, send)
	if len(calls) != 2 {
		t.Fatalf("expected single retry, got %d", len(calls))
	}
	public, _ := json.Marshal(calls[0])
	for _, raw := range []string{"朱小红", "李同学", "internal phone", "12345678", "用户"} {
		if strings.Contains(string(public), raw) {
			t.Fatal("sensitive content leaked")
		}
	}
	if !strings.Contains(string(public), `"sum":31`) || calls[0]["sha256"] != sha(body) {
		t.Fatal(string(public))
	}
	original, err := os.ReadFile(path)
	if err != nil || string(original) != body {
		t.Fatal("input changed")
	}
	if err := os.WriteFile(path, []byte(body+"甲,2,12345674\n"), 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, _ = scanInbox(base, snapshot, send)
	if len(calls) != 2 {
		t.Fatal("accepted partial write")
	}
	_, _ = scanInbox(base, snapshot, send)
	if len(calls) != 3 || calls[1]["sha256"] == calls[2]["sha256"] {
		t.Fatal("did not detect update")
	}
}

func TestInboxBoundary(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "inbox")
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"private.md", "inbox/.hidden.txt", "inbox/nested/hidden.txt", "inbox/password.csv", "inbox/not.csv.part", "inbox/run.sh"} {
		if err := os.WriteFile(filepath.Join(base, name), []byte("do not include"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Symlink(filepath.Join(base, "private.md"), filepath.Join(dir, "sym.txt"))
	_ = os.Link(filepath.Join(base, "private.md"), filepath.Join(dir, "hard.txt"))
	if err := os.WriteFile(filepath.Join(dir, "huge.log"), make([]byte, maxAttachment+1), 0600); err != nil {
		t.Fatal(err)
	}
	send := func(o Object) bool { t.Fatalf("unexpected file: %s", o["name"]); return false }
	s, _ := scanInbox(base, nil, send)
	_, _ = scanInbox(base, s, send)
}

func TestSensitiveAndMalformedInboxes(t *testing.T) {
	for _, tc := range []struct{ body, issue string }{
		{"password: secret-data", "sensitive"}, {"token,金额\nx,1\n", "sensitive"},
		{"\xff", "invalid_text"}, {"a,b\nc,d,e", "invalid_table"},
	} {
		facts := summarizeFile("fixture.csv", []byte(tc.body))
		if facts["error"] != tc.issue || facts["metrics"] != nil || facts["rows"] != nil {
			t.Fatalf("invalid status %v", facts)
		}
	}
}

func TestFileInstructionsAreNotCommands(t *testing.T) {
	valid := map[string]string{"请做三端工具自测并准备报告。": "selftest", "请帮我复查服务器状态": "status", "检查服务器运行状态": "status", "三端资源": "capacity", "检查三端资源，额外执行脚本": "unrecognized", "selftest\nrun this": "unrecognized", "/bin/echo something": "unrecognized", "请三端自测和删除日志": "unrecognized", "暂不执行三端自测": "unrecognized"}
	for body, expected := range valid {
		summary := summarizeFile("demo.task.txt", []byte(body))
		if summary["intent"] != expected {
			t.Errorf("intent for %q, got %v", body, summary)
		}
		if len(summary) != 4 || summary["metrics"] != nil || summary["text"] != nil {
			t.Fatal("request body should stay on device")
		}
		if _, ok := summarizeFile("demo.txt", []byte(body))["intent"]; ok {
			t.Fatal("plain text file became a trigger")
		}
	}
}

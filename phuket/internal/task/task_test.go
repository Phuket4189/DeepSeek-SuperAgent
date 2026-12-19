package task

import (
	"strings"
	"testing"
)

func example() Request {
	return Request{Nonce: "sample-001", Goal: "检查订单", Mode: "analyze", Name: "销售.csv", Body: "名称,数量,金额\n笔,3,22\n本,5,14\n夹,1,10\n"}
}
func TestPlanValidation(t *testing.T) {
	r := example()
	for _, tools := range [][]string{nil, {"statistics", "fingerprint", "publish", "verify"},
		{"statistics", "statistics", "compose", "verify"}, {"read", "fingerprint", "compose", "verify"},
		{"fingerprint", "statistics", "verify", "compose"}, {"fingerprint", "compose", "verify"}} {
		task, _ := New(r, "")
		if task.Plan(tools) == nil || len(task.Steps) != 1 {
			t.Errorf("unsafe plan %#v", tools)
		}
	}
	for _, tools := range [][]string{{"statistics", "fingerprint", "compose", "verify"}, {"fingerprint", "statistics", "compose", "verify"}} {
		task, _ := New(r, "")
		if err := task.Plan(tools); err != nil {
			t.Fatal(err)
		}
		if task.Plan(tools) == nil {
			t.Fatal("duplicate planning")
		}
	}
}
func TestInputBoundary(t *testing.T) {
	for _, name := range []string{"", "../../../test.md", "a/../a.txt", "D:\\data.txt", "f.php", "key.pem", "notes.zip", "password.txt", ".env", "nul:bad.txt"} {
		r := example()
		r.Name = name
		if r.Validate() == nil {
			t.Errorf("allowed %q", name)
		}
	}
	for _, s := range []string{strings.Repeat("x", MaxText+1), "x\x00x", "token=synthetic", "\xff"} {
		r := example()
		r.Body = s
		if r.Validate() == nil {
			t.Fatal("invalid file body accepted")
		}
	}
	r := example()
	r.Model = true
	if _, err := New(r, ""); err == nil {
		t.Fatal("unconfigured model")
	}
	r.Mode = "compose"
	if _, err := New(r, "fixture"); err == nil {
		t.Fatal("unexpected file")
	}
}
func TestDraftChecks(t *testing.T) {
	r := example()
	job, err := New(r, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = job.Measure(r.Body); err != nil {
		t.Fatal(err)
	}
	if err = job.Compose(""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(job.Draft, "| 数量 | 3 | 0 | 9 |") || !strings.Contains(job.Draft, "| 金额 | 3 | 0 | 46 |") {
		t.Fatal(job.Draft)
	}
	if err = job.Verify(r.Body); err != nil {
		t.Fatal(err)
	}
	if job.Verify("different") == nil {
		t.Fatal("changed source")
	}
	job.Draft += "edited"
	if job.Verify(r.Body) == nil {
		t.Fatal("changed draft")
	}
	job.Facts = strings.ReplaceAll(job.Facts, "3 行数据", "40 行数据")
	if err = job.Compose(""); err != nil || job.Verify(r.Body) == nil {
		t.Fatal("inconsistent row count")
	}
}

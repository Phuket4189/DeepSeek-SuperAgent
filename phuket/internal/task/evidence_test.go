package task

import (
	"strings"
	"testing"
)

func TestRecomputeEvidenceBeforeUse(t *testing.T) {
	r := example()
	job, _ := New(r, "")
	if err := job.Measure(r.Body); err != nil {
		t.Fatal(err)
	}
	facts := job.Facts
	for _, edit := range [][2]string{
		{"| 46 |", "| 36 |"}, {"| 数量 | 3 | 0 |", "| 数量 | 2 | 1 |"},
		{"| 15.333333 |", "| 11.1 |"}, {"名称", "new"},
	} {
		job.Facts = strings.ReplaceAll(facts, edit[0], edit[1])
		if job.Facts == facts {
			t.Fatal("bad fixture", edit)
		}
		if job.Compose("") != nil || job.CheckEvidence(r.Body) == nil || job.Verify(r.Body) == nil {
			t.Fatal("accepted forged evidence", edit)
		}
	}
	for _, tc := range []struct {
		file, raw string
		good      bool
	}{
		{"x.tsv", "\ufeffx\ty\r\n0.1\t0\r\n0.2\t\r\n-0.3\t0\r\n", true},
		{"x.csv", "a,b\n10000000000000000,x\n1,y\n-10000000000000000,z\n", false},
		{"x.csv", "a,b\n1e308,x\n1e308,y\n", false},
		{"x.csv", "a,b\nabc,NaN\n,0\n", true},
		{"x.csv", "\"a|b\",c\n\"two\nlines\",6\n", true},
		{"x.md", "one\ntwo\n", true},
	} {
		r.Name, r.Body = tc.file, tc.raw
		job, _ = New(r, "")
		if err := job.Measure(r.Body); err != nil {
			t.Fatal(err)
		}
		if err := job.CheckEvidence(r.Body); (err == nil) != tc.good {
			t.Errorf("%q: %v", tc.raw, err)
		}
	}
}

func TestNoExtraneousModelEvidence(t *testing.T) {
	r := example()
	r.Mode = "hash"
	job, _ := New(r, "")
	job.Facts = "not authorized to leave this task"
	if job.CheckEvidence(r.Body) == nil {
		t.Fatal("unrequested evidence")
	}
}

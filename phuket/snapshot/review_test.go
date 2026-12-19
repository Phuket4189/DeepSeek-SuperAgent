package snapshot

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func pass(context.Context, Reader) error { return nil }
func TestImpactGraph(t *testing.T) {
	suite := Suite{Version: "v1", Units: map[string][]string{
		"base": nil, "shared": {"base"}, "ios": {"shared"}, "android": {"shared"}, "docs": nil, "uncovered": nil,
	}, Checks: []Check{
		{"common", nil, pass}, {"ios", []string{"ios"}, pass}, {"android", []string{"android"}, pass}, {"docs", []string{"docs"}, pass},
	}}
	for _, tc := range []struct {
		edit []Edit
		want string
		full bool
	}{
		{[]Edit{{Path: "base"}}, "common,ios,android", false},
		{[]Edit{{Path: "android"}}, "common,android", false},
		{[]Edit{{Path: "docs"}, {Path: "ios"}}, "common,ios,docs", false},
		{[]Edit{{Path: "unknown"}}, "common,ios,android,docs", true},
		{[]Edit{{Path: "uncovered"}}, "common,ios,android,docs", true},
	} {
		tests, all, err := selectTests(suite, tc.edit)
		var names []string
		for _, c := range tests {
			names = append(names, c.Name)
		}
		if err != nil || all != tc.full || strings.Join(names, ",") != tc.want {
			t.Fatal(tc, names, err)
		}
	}
	suite.Units["base"] = []string{"ios"}
	got, all, err := selectTests(suite, []Edit{{Path: "base"}})
	if err != nil || all || len(got) != 3 {
		t.Fatal("cycle traversal", err)
	}
}

func TestReviewDependsOnOriginAndFinalMergedBytes(t *testing.T) {
	s := storage(t, NewScope())
	dir := t.TempDir()
	writeFile(t, dir, "file.txt", "one\ntwo\nthree\nfour\n")
	start := manifest(t, s, dir, Options{})
	w := working(t, s, start)
	writeFile(t, w, "file.txt", "one\ntwo\nthree\nFOUR\n")
	remote := after(t, s, start, w, Options{})
	writeFile(t, dir, "file.txt", "ONE\ntwo\nthree\nfour\n")
	check := func(ctx context.Context, r Reader) error {
		data, err := r.Read("file.txt")
		if err != nil || string(data) != "ONE\ntwo\nthree\nFOUR\n" {
			return errors.New("wrong merged candidate")
		}
		return nil
	}
	suite := Suite{Version: "v1", Units: map[string][]string{"file.txt": nil}, Checks: []Check{{"merged", []string{"file.txt"}, check}}}
	fail := suite
	fail.Checks = []Check{{"bad", nil, func(context.Context, Reader) error { return errors.New("fixture") }}}
	var previous string
	for _, tc := range []struct {
		origin string
		auto   bool
		suite  Suite
		state  string
	}{
		{"requested", true, suite, "eligible"}, {"requested", false, suite, "review"}, {"discovered", true, suite, "review"},
		{"requested", true, Suite{}, "unverified"}, {"requested", true, fail, "failed"},
	} {
		d := Delivery{ID: NewScope(), Origin: tc.origin, Auto: tc.auto, Start: start, Writable: []string{"file.txt"}}
		target, err := s.Bind(dir, d, tc.suite)
		if err != nil {
			t.Fatal(err)
		}
		review, err := target.Prepare(t.Context(), remote)
		if err != nil || review.State != tc.state || review.ID() == previous {
			t.Fatal(tc.state, review.State, err)
		}
		if !reflect.DeepEqual(review.Plan.Edits, []Edit{{"file.txt", "merge"}}) {
			t.Fatal("wrong delta")
		}
		if review.Evidence.Candidate != review.Plan.Candidate {
			t.Fatal("test target differs from candidate")
		}
		if readFile(t, dir, "file.txt") != "ONE\ntwo\nthree\nfour\n" {
			t.Fatal("premature write")
		}
		previous = review.ID()
	}
}

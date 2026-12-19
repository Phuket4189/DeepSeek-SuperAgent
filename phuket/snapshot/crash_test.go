package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

type crashInput struct {
	Store, Scope, Dir, At string
	Delivery              Delivery
	Review                Review
}

func TestCrashFixtureChild(t *testing.T) {
	// Only a parent test that created the fresh synthetic fixture can invoke
	// this interruption path. No execution hook is linked into the product.
	if os.Getenv("PHUKET_TEST_CRASH_CHILD") != "1" {
		t.Skip("subprocess helper")
	}
	var q crashInput
	if err := json.NewDecoder(os.Stdin).Decode(&q); err != nil {
		t.Fatal(err)
	}
	if filepath.Base(q.Dir) != "crash-project" || readFile(t, q.Dir, "example.txt") != "initial" {
		t.Fatal("invalid fixture")
	}
	s, err := Open(q.Store, q.Scope)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	target, err := s.Bind(q.Dir, q.Delivery, crashChecks())
	if err != nil {
		t.Fatal(err)
	}
	target.interrupt = func(at string, index int) error {
		if at == q.At {
			os.Exit(86)
		}
		return nil
	}
	_, err = target.Decide(t.Context(), q.Review, q.Review.ID(), "automatic")
	t.Fatal("did not exit at requested boundary", err)
}
func crashChecks() Suite {
	return Suite{Version: "isolated-1", Checks: []Check{{"verify", nil, func(_ context.Context, r Reader) error {
		b, e := r.Read("example.txt")
		if e != nil || string(b) != "verified" {
			return ErrUnverified
		}
		return nil
	}}}}
}
func TestAbruptProcessExit(t *testing.T) {
	for _, phase := range []string{"staged", "moved", "linked", "item", "receipt"} {
		t.Run(phase, func(t *testing.T) {
			s := storage(t, NewScope())
			dir := filepath.Join(t.TempDir(), "crash-project")
			writeFile(t, dir, "example.txt", "initial")
			start := manifest(t, s, dir, Options{})
			work := working(t, s, start)
			writeFile(t, work, "example.txt", "verified")
			ret := after(t, s, start, work, Options{})
			d := Delivery{ID: NewScope(), Origin: "requested", Auto: true, Start: start, Writable: []string{"example.txt"}}
			target, err := s.Bind(dir, d, crashChecks())
			if err != nil {
				t.Fatal(err)
			}
			v, err := target.Prepare(t.Context(), ret)
			if err != nil {
				t.Fatal(err)
			}
			q := crashInput{filepath.Dir(s.dir), s.scope, dir, phase, d, v}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			child := exec.CommandContext(t.Context(), exe, "-test.run=^TestCrashFixtureChild$")
			child.Env = append(os.Environ(), "PHUKET_TEST_CRASH_CHILD=1")
			pipe, err := child.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			if err = child.Start(); err != nil {
				t.Fatal(err)
			}
			if err = json.NewEncoder(pipe).Encode(q); err != nil {
				t.Fatal(err)
			}
			if err = pipe.Close(); err != nil {
				t.Fatal(err)
			}
			var exit *exec.ExitError
			if err = child.Wait(); !errors.As(err, &exit) || exit.ExitCode() != 86 {
				t.Fatal("unexpected exit", err)
			}
			result, err := target.Decide(t.Context(), v, v.ID(), "automatic")
			if err != nil || result.Completed != 1 || result.State != "applied" || readFile(t, dir, "example.txt") != "verified" {
				t.Fatal("failed reconciliation", err)
			}
			again, err := target.Decide(t.Context(), v, v.ID(), "automatic")
			if err != nil || again != result {
				t.Fatal("receipt changed", err)
			}
		})
	}
}

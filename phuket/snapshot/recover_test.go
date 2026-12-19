package snapshot

import (
	"errors"
	"testing"
)

func TestDeliberateMissingOriginalRecovery(t *testing.T) {
	for _, at := range []string{"normal", "during-link", "user-edit", "intervening-edit"} {
		t.Run(at, func(t *testing.T) {
			job := change(t, "requested", true, false)
			job.interrupt("publishing")
			if _, err := job.decide(t, "automatic"); !errors.Is(err, crashed) {
				t.Fatal(err)
			}
			job.restart(t)
			if _, err := job.decide(t, "automatic"); !errors.Is(err, ErrUncertain) {
				t.Fatal("blind retry", err)
			}
			recover := func() (Receipt, error) {
				return job.target.RestoreMissing(t.Context(), job.review, job.review.ID(), "a.txt")
			}
			if _, err := job.target.RestoreMissing(t.Context(), job.review, job.review.ID(), "b.txt"); !errors.Is(err, ErrChanged) {
				t.Fatal("wrong path accepted")
			}
			switch at {
			case "user-edit":
				writeFile(t, job.dir, "a.txt", "newer")
			case "intervening-edit":
				job.target.interrupt = func(stage string, index int) error {
					if stage == "restore-intent" {
						writeFile(t, job.dir, "a.txt", "newer")
					}
					return nil
				}
			case "during-link":
				job.interrupt("restore-linked")
				if _, err := recover(); !errors.Is(err, crashed) {
					t.Fatal(err)
				}
				job.restart(t)
			}
			got, err := recover()
			if at == "user-edit" || at == "intervening-edit" {
				if !errors.Is(err, ErrChanged) || readFile(t, job.dir, "a.txt") != "newer" {
					t.Fatal("lost user update", err)
				}
				return
			}
			if err != nil || got.State != "restored" || got.Completed != 0 || got.RecoveryPath != "a.txt" {
				t.Fatal(got, err)
			}
			job.check(t, false)
			if _, err = job.decide(t, "automatic"); !errors.Is(err, ErrChanged) {
				t.Fatal("restored job resumed", err)
			}
			writeFile(t, job.dir, "a.txt", "newer")
			replay, err := recover()
			if err != nil || replay != got || readFile(t, job.dir, "a.txt") != "newer" {
				t.Fatal("restoration replay modified file")
			}
		})
	}
}

package snapshot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"

	"github.com/gofrs/flock"
)

type Receipt struct {
	Task         string `json:"task"`
	Review       string `json:"review"`
	Action       string `json:"decision"`
	Previous     string `json:"previous"`
	Candidate    string `json:"candidate"`
	Completed    int    `json:"completed_files"`
	State        string `json:"state"`
	RecoveryPath string `json:"explicit_restore_path,omitempty"`
}
type journal struct {
	Receipt
	Policy string `json:"policy"`
	Folder string `json:"folder"`
	Phase  string `json:"phase"`
	Index  string `json:"index"`
}

func (t *Target) logName() string { return "receipt-" + t.delivery.ID + ".json" }
func (t *Target) load() (*journal, error) {
	data, err := readSmall(t.store.root, t.logName(), 8192)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record journal
	if json.Unmarshal(data, &record) != nil || !bytes.Equal(data, encode(record)) ||
		record.Policy != t.policy || record.Task != t.delivery.ID || !scopeRE.MatchString(record.Folder) {
		return nil, ErrCorrupt
	}
	return &record, nil
}
func (t *Target) save(j *journal) error {
	r := t.store.root
	temp := ".part-" + NewScope()
	f, err := r.OpenFile(temp, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer r.Remove(temp)
	if _, err = f.Write(encode(j)); err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = r.Rename(temp, t.logName()); err != nil {
		return err
	}
	return syncDir(r, ".")
}
func syncDir(r *os.Root, dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	f, err := r.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}
func (t *Target) stopAt(j *journal, event string) error {
	if t.interrupt != nil {
		return t.interrupt(event, j.Completed)
	}
	return nil
}
func (t *Target) indexSeal(ctx context.Context, r *os.Root) (string, error) {
	_, err := r.Lstat(".git")
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	b, err := git(ctx, t.dir, "ls-files", "--cached", "--stage", "-t", "-z")
	if err != nil {
		return "", err
	}
	return hash(b), nil
}

func (t *Target) deliveryLock() (*flock.Flock, error) {
	lpath := filepath.Join(t.store.dir, "delivery.lock")
	if info, err := os.Lstat(lpath); err == nil && !info.Mode().IsRegular() {
		return nil, ErrUnsafe
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	lock := flock.New(lpath)
	if err := lock.Lock(); err != nil {
		return nil, err
	}
	return lock, nil
}

// Decide is a target-local API, not a remotely callable execution tool.
// The operator must supply the exact review ID that was displayed. Never
// reinterpret an action on an earlier revision as approval of a new one.
func (t *Target) Decide(ctx context.Context, review Review, expected, action string) (Receipt, error) {
	if review.Policy != t.policy || expected != review.ID() || review.Plan.Start != t.delivery.Start {
		return Receipt{}, ErrChanged
	}
	if action != "approve" && action != "reject" && action != "automatic" {
		return Receipt{}, ErrApproval
	}
	lock, err := t.deliveryLock()
	if err != nil {
		return Receipt{}, err
	}
	defer lock.Close()
	j, err := t.load()
	if err != nil {
		return Receipt{}, err
	}
	if j != nil {
		if j.Review != expected || j.Action != action || j.Candidate != review.Plan.Candidate || j.Previous != review.Plan.Local ||
			j.Completed < 0 || j.Completed > len(review.Plan.Edits) {
			return Receipt{}, ErrChanged
		}
		if j.State == "applied" || j.State == "rejected" {
			return j.Receipt, nil
		}
		if j.State == "restored" || j.State == "restoring" {
			return j.Receipt, ErrChanged
		}
		if j.State != "writing" {
			return Receipt{}, ErrUncertain
		}
	}
	if err = t.stillHere(); err != nil {
		return Receipt{}, err
	}
	r, err := os.OpenRoot(t.dir)
	if err != nil {
		return Receipt{}, err
	}
	defer r.Close()
	if j == nil {
		// Fresh local checks, with all inputs and test outcomes bound into ID.
		fresh, err := t.Prepare(ctx, review.Plan.Remote)
		if err != nil {
			return Receipt{}, err
		}
		if fresh.ID() != expected {
			return Receipt{}, ErrChanged
		}
		review = fresh
		j = &journal{Receipt: Receipt{Task: t.delivery.ID, Review: expected, Action: action, Previous: review.Plan.Local,
			Candidate: review.Plan.Candidate, State: "writing"}, Policy: t.policy, Folder: NewScope()}
		if action == "reject" {
			j.State = "rejected"
			if err = t.save(j); err != nil {
				return Receipt{}, err
			}
			return j.Receipt, nil
		}
		if !review.Evidence.Passed() || review.State != "eligible" && review.State != "review" {
			return Receipt{}, ErrUnverified
		}
		if action == "automatic" && (review.State != "eligible" || t.delivery.Origin != "requested" || !t.delivery.Auto) {
			return Receipt{}, ErrApproval
		}
		if j.Index, err = t.indexSeal(ctx, r); err != nil {
			return Receipt{}, err
		}
		if err = t.save(j); err != nil {
			return Receipt{}, err
		}
	} else {
		// A restart must still have the same test suite and candidate bytes.
		proof, err := t.store.verifyCandidate(ctx, t.suite, review.Plan)
		if err != nil {
			return j.Receipt, err
		}
		if !proof.Passed() || !bytes.Equal(encode(proof), encode(review.Evidence)) {
			return j.Receipt, ErrUnverified
		}
	}
	if err = t.execute(ctx, r, j, review.Plan); err != nil {
		return j.Receipt, err
	}
	return j.Receipt, nil
}
func (t *Target) checkCurrent(ctx context.Context, r *os.Root, j *journal, plan Plan, before, after Manifest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := t.stillHere(); err != nil {
		return err
	}
	seal, err := t.indexSeal(ctx, r)
	if err != nil || seal != j.Index {
		return ErrChanged
	}
	// A currently moving file may be absent or have two links, so it is
	// reconciled separately using the corresponding backup and staged file.
	options := t.delivery.Options
	options.Required = nil
	now, err := t.store.scan(ctx, t.dir, options, false)
	if err != nil {
		return err
	}
	if now.Manifest.Base != before.Base {
		return ErrChanged
	}
	committed := map[string]bool{}
	for _, op := range plan.Edits[:j.Completed] {
		committed[op.Path] = true
	}
	skip := ""
	if j.Phase != "" && j.Completed < len(plan.Edits) {
		skip = plan.Edits[j.Completed].Path
	}
	for _, p := range uniqueNames(before, after, now.Manifest) {
		if p == skip {
			continue
		}
		want, _ := before.File(p)
		if committed[p] {
			want, _ = after.File(p)
		}
		actual, _ := now.Manifest.File(p)
		if !sameFile(actual, want) {
			return fmt.Errorf("%w，停止后续文件", ErrChanged)
		}
		if want.Path == "" {
			if _, err = r.Lstat(filepath.FromSlash(p)); !errors.Is(err, os.ErrNotExist) {
				return ErrChanged
			}
		}
	}
	return nil
}
func (t *Target) execute(ctx context.Context, r *os.Root, j *journal, p Plan) error {
	before, err := t.store.Verified(ctx, p.Local)
	if err != nil {
		return err
	}
	after, err := t.store.Verified(ctx, p.Candidate)
	if err != nil {
		return err
	}
	if err = t.checkCurrent(ctx, r, j, p, before, after); err != nil {
		return err
	}
	folder := ".phuket-apply-" + j.Folder
	if err = r.Mkdir(folder, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	st, err := r.Lstat(folder)
	if err != nil || !st.IsDir() || !compatible(t.dirInfo, st) || runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return ErrUnsafe
	}
	for j.Completed < len(p.Edits) {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = t.stillHere(); err != nil {
			return err
		}
		op := p.Edits[j.Completed]
		previous, _ := before.File(op.Path)
		next, _ := after.File(op.Path)
		if err = t.install(ctx, r, j, folder, op.Path, previous, next); err != nil {
			return err
		}
		j.Completed++
		j.Phase = ""
		if err = t.save(j); err != nil {
			return err
		}
		if err = t.stopAt(j, "item"); err != nil {
			return err
		}
	}
	if err = t.checkCurrent(ctx, r, j, p, before, after); err != nil {
		return err
	}
	j.State = "applied"
	if err = t.save(j); err != nil {
		j.State = "writing"
		return err
	}
	if err = t.stopAt(j, "receipt"); err != nil {
		return err
	}
	// The original manifest and its content remain in the private store.
	// Remove only intact backups created by this transaction.
	for index, op := range p.Edits {
		old, ok := before.File(op.Path)
		if !ok {
			continue
		}
		name := filepath.Join(folder, fmt.Sprintf("old-%d", index))
		if matches(ctx, r, name, old) {
			_ = r.Remove(name)
		}
	}
	_ = r.Remove(folder)
	return nil
}

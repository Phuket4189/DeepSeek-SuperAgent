package snapshot

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// RestoreMissing is a separate, explicitly requested target-local decision.
// It restores only the absent original of the interrupted operation, not any
// previously completed files. Never call it as part of automatic retry.
func (t *Target) RestoreMissing(ctx context.Context, review Review, expected, path string) (Receipt, error) {
	if review.Policy != t.policy || expected != review.ID() || exclusion(path) != "" {
		return Receipt{}, ErrChanged
	}
	lock, err := t.deliveryLock()
	if err != nil {
		return Receipt{}, err
	}
	defer lock.Close()
	record, err := t.load()
	if err != nil {
		return Receipt{}, err
	}
	if record == nil || record.Review != expected || record.Completed < 0 || record.Completed >= len(review.Plan.Edits) ||
		record.Previous != review.Plan.Local || record.Candidate != review.Plan.Candidate || review.Plan.Edits[record.Completed].Path != path {
		return Receipt{}, ErrChanged
	}
	if record.State == "restored" {
		if record.RecoveryPath != path {
			return Receipt{}, ErrChanged
		}
		return record.Receipt, nil
	}
	if (record.State != "writing" && record.State != "restoring") || (record.Phase != "moved" && record.Phase != "publishing") {
		return Receipt{}, ErrUncertain
	}
	if err = t.stillHere(); err != nil {
		return Receipt{}, err
	}
	previous, err := t.store.Verified(ctx, record.Previous)
	if err != nil {
		return Receipt{}, err
	}
	original, exists := previous.File(path)
	if !exists {
		return Receipt{}, ErrUncertain
	}
	r, err := os.OpenRoot(t.dir)
	if err != nil {
		return Receipt{}, err
	}
	defer r.Close()
	seal, err := t.indexSeal(ctx, r)
	if err != nil || seal != record.Index {
		return Receipt{}, ErrChanged
	}
	folder := ".phuket-apply-" + record.Folder
	st, err := r.Lstat(folder)
	if err != nil || !st.IsDir() || !compatible(t.dirInfo, st) || runtime.GOOS != "windows" && st.Mode().Perm()&0077 != 0 {
		return Receipt{}, ErrUnsafe
	}
	name := filepath.FromSlash(path)
	if err = ensureParents(r, t.dirInfo, name, false); err != nil {
		return Receipt{}, err
	}
	backup := filepath.Join(folder, fmt.Sprintf("old-%d", record.Completed))
	if !matches(ctx, r, backup, original) {
		return Receipt{}, ErrChanged
	}
	_, lookup := r.Lstat(name)
	if lookup == nil {
		if record.State != "restoring" || !sameEntry(r, name, backup) || !matches(ctx, r, name, original) {
			return Receipt{}, ErrChanged
		}
	} else {
		if !errors.Is(lookup, os.ErrNotExist) {
			return Receipt{}, lookup
		}
		if record.State == "restoring" {
			return Receipt{}, ErrUncertain
		}
		// Commit the explicit recovery decision before installing an
		// exclusive link. An intervening edit always wins.
		record.State = "restoring"
		record.RecoveryPath = path
		if err = t.save(record); err != nil {
			return Receipt{}, err
		}
		if err = t.stopAt(record, "restore-intent"); err != nil {
			return record.Receipt, err
		}
		if err = r.Link(backup, name); errors.Is(err, os.ErrExist) {
			return record.Receipt, ErrChanged
		} else if err != nil {
			return record.Receipt, err
		}
		if err = syncDir(r, filepath.Dir(name)); err != nil {
			return record.Receipt, err
		}
		if err = t.stopAt(record, "restore-linked"); err != nil {
			return record.Receipt, err
		}
	}
	if !sameEntry(r, backup, name) || !matches(ctx, r, name, original) {
		return record.Receipt, ErrChanged
	}
	record.State = "restored"
	if err = t.save(record); err != nil {
		return Receipt{}, err
	}
	if sameEntry(r, backup, name) {
		_ = r.Remove(backup)
	}
	// The recovery journal remains terminal, including the count of files
	// already installed. Staged content stays private for inspection.
	return record.Receipt, nil
}

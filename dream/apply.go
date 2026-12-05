package dream

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
)

// KeepDreams is how many non-pending dreams pruning keeps, and so how many
// can still be undone.
const KeepDreams = 10

const (
	lockName    = ".lock"
	proposedDir = "proposed"
	beforeDir   = "before"
	newDirMode  = 0o755
)

// Suffixes for the folders an apply or undo makes beside a symlinked store's
// target: stage holds the incoming copy, old the store it replaces.
var (
	applyTags = swapTags{stage: ".dream-", old: ".before-"}
	undoTags  = swapTags{stage: ".undo-", old: ".applied-"}
)

// StaleError refuses an apply because the live store changed after the dream
// started.
func lockDreams(dreamsDir string) (func() error, error) {
	return core.LockPath(filepath.Join(dreamsDir, lockName))
}

// Apply replaces the live store at memDir with the dream's proposal and
// keeps the replaced store in <id>/before/. It works from the record on disk
// (m supplies the id), which must be pending; a live store that no longer
// matches the record's base marks the dream stale and returns *StaleError.
// On any other error the live store is left as it was, unless the error
// says where the old store now is. A *FollowUpError means the apply took
// effect. Logging the event is the caller's job.
func Apply(memDir, dreamsDir string, m Meta) (Meta, error) {
	return apply(osOps, memDir, dreamsDir, m)
}

func apply(ops fsOps, memDir, dreamsDir string, m Meta) (Meta, error) {
	if !ValidID(m.ID) {
		return m, fmt.Errorf("dream: apply: invalid id %q", m.ID)
	}
	release, err := lockDreams(dreamsDir)
	if err != nil {
		return m, fmt.Errorf("dream %s: apply: %w", m.ID, err)
	}
	// Closing drops the lock; a close error cannot undo work already done.
	defer func() { _ = release() }()

	cur, err := Load(dreamsDir, m.ID)
	if err != nil {
		return m, err
	}
	if cur.State != Pending {
		return cur, fmt.Errorf("dream %s is %s, not pending", cur.ID, cur.State)
	}
	live, err := HashTree(memDir)
	if err != nil {
		return cur, err
	}
	if changed := ChangedPaths(cur.Base, live); len(changed) > 0 {
		stale := cur
		stale.State = Stale
		if err := ops.save(dreamsDir, stale); err != nil {
			return cur, errors.Join(&StaleError{Paths: changed}, err)
		}
		return stale, &StaleError{Paths: changed}
	}
	idDir := filepath.Join(dreamsDir, cur.ID)
	proposed, before := filepath.Join(idDir, proposedDir), filepath.Join(idDir, beforeDir)
	if err := checkProposal(proposed, cur); err != nil {
		return cur, err
	}

	err = swap(ops, memDir, proposed, before, cur.ID, applyTags)
	if err != nil && !isLeftover(err) {
		return cur, fmt.Errorf("dream %s: apply: %w", cur.ID, err)
	}
	// The swap took effect; a leftover is reported after saving.
	return finishApply(ops, memDir, dreamsDir, cur, proposed, before, err)
}

// finishApply records a swapped-in proposal. If the record cannot be saved
// the swap is reversed, so the store and the record never disagree.
func finishApply(ops fsOps, memDir, dreamsDir string, cur Meta, proposed, before string, leftover error) (Meta, error) {
	applied := cur
	applied.State = Applied
	if err := ops.save(dreamsDir, applied); err != nil {
		// Whatever is left of proposed/ is a partial copy of the now-live
		// proposal; clear it so the reverse swap has somewhere to put it.
		if rbErr := clearCopy(proposed); rbErr != nil {
			return cur, fmt.Errorf("dream %s: apply: record it: %v; reversing the swap failed, so the proposal is live: %w",
				cur.ID, err, rbErr)
		}
		if rbErr := swap(ops, memDir, before, proposed, cur.ID, undoTags); rbErr != nil && !isLeftover(rbErr) {
			return cur, fmt.Errorf("dream %s: apply: record it: %v; reversing the swap also failed, so the proposal is live: %w",
				cur.ID, err, rbErr)
		}
		return cur, fmt.Errorf("dream %s: apply: record it: %w (the old store is back in place)", cur.ID, err)
	}
	var follow []error
	if leftover != nil {
		follow = append(follow, leftover)
	}
	if err := SetWatermark(dreamsDir, applied.EndedAt); err != nil {
		follow = append(follow, err)
	}
	if len(follow) > 0 {
		return applied, &FollowUpError{ID: applied.ID, Err: errors.Join(follow...)}
	}
	return applied, nil
}

// checkProposal refuses a proposed/ that is missing, a link, or no longer
// matches the hashes recorded when it was written.
func checkProposal(dir string, m Meta) error {
	fi, err := os.Lstat(dir)
	if err != nil {
		return fmt.Errorf("dream %s: proposal: %w", m.ID, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("dream %s: proposal %s is not a folder", m.ID, dir)
	}
	got, err := HashTree(dir)
	if err != nil {
		return err
	}
	if changed := ChangedPaths(m.Proposed, got); len(changed) > 0 {
		return fmt.Errorf("dream %s: proposal changed since it was written (%s); re-run jas dream",
			m.ID, strings.Join(changed, ", "))
	}
	return nil
}

// Undo puts back the store an applied dream replaced. It works from the
// record on disk, which must be applied, and refuses when the live store no
// longer matches the proposal. With no before/ folder it restores an absent
// store when the dream's base was empty and returns *PrunedError otherwise.
// It leaves the watermark alone. Error and *FollowUpError meanings are as
// for Apply.
func Undo(memDir, dreamsDir string, m Meta) (Meta, error) {
	return undo(osOps, memDir, dreamsDir, m)
}

func undo(ops fsOps, memDir, dreamsDir string, m Meta) (Meta, error) {
	if !ValidID(m.ID) {
		return m, fmt.Errorf("dream: undo: invalid id %q", m.ID)
	}
	idDir := filepath.Join(dreamsDir, m.ID)
	if _, err := os.Stat(filepath.Join(idDir, dreamFile)); errors.Is(err, fs.ErrNotExist) {
		return m, &PrunedError{ID: m.ID}
	}
	release, err := lockDreams(dreamsDir)
	if err != nil {
		return m, fmt.Errorf("dream %s: undo: %w", m.ID, err)
	}
	defer func() { _ = release() }() // see apply

	cur, err := Load(dreamsDir, m.ID)
	if err != nil {
		return m, err
	}
	if cur.State != Applied {
		return cur, fmt.Errorf("dream %s is %s, not applied", cur.ID, cur.State)
	}
	proposed, before := filepath.Join(idDir, proposedDir), filepath.Join(idDir, beforeDir)
	hasBefore, err := pathExists(before)
	if err != nil {
		return cur, err
	}
	if !hasBefore && len(cur.Base) > 0 {
		return cur, &PrunedError{ID: cur.ID}
	}
	if err := checkUndoable(memDir, before, hasBefore, cur); err != nil {
		return cur, err
	}
	// proposed/ only ever holds a copy of the proposal, which is live and
	// verified above, so a leftover one is safe to drop.
	if err := os.RemoveAll(proposed); err != nil {
		return cur, fmt.Errorf("dream %s: undo: clear %s: %w", cur.ID, proposed, err)
	}

	err = swap(ops, memDir, before, proposed, cur.ID, undoTags)
	if err != nil && !isLeftover(err) {
		return cur, fmt.Errorf("dream %s: undo: %w", cur.ID, err)
	}
	leftover := err
	undone := cur
	undone.State = Undone
	if err := ops.save(dreamsDir, undone); err != nil {
		// As in finishApply: before/ now only holds a partial copy of the
		// live store.
		if rbErr := clearCopy(before); rbErr != nil {
			return cur, fmt.Errorf("dream %s: undo: record it: %v; reversing the swap failed, so the old store is live: %w",
				cur.ID, err, rbErr)
		}
		if rbErr := swap(ops, memDir, proposed, before, cur.ID, applyTags); rbErr != nil && !isLeftover(rbErr) {
			return cur, fmt.Errorf("dream %s: undo: record it: %v; reversing the swap also failed, so the old store is live: %w",
				cur.ID, err, rbErr)
		}
		return cur, fmt.Errorf("dream %s: undo: record it: %w (the proposal is back in place)", cur.ID, err)
	}
	if leftover != nil {
		return undone, &FollowUpError{ID: undone.ID, Err: leftover}
	}
	return undone, nil
}

// checkUndoable refuses when the live store changed since the apply or the
// kept old store no longer matches the base it was taken as.
func checkUndoable(memDir, before string, hasBefore bool, m Meta) error {
	live, err := HashTree(memDir)
	if err != nil {
		return err
	}
	if changed := ChangedPaths(m.Proposed, live); len(changed) > 0 {
		return fmt.Errorf("memory changed since dream %s was applied (%s); undo refused",
			m.ID, strings.Join(changed, ", "))
	}
	if !hasBefore {
		return nil
	}
	kept, err := HashTree(before)
	if err != nil {
		return err
	}
	if changed := ChangedPaths(m.Base, kept); len(changed) > 0 {
		return fmt.Errorf("dream %s: the kept old store %s no longer matches (%s); undo refused",
			m.ID, before, strings.Join(changed, ", "))
	}
	return nil
}

// Discard marks a pending dream discarded, moves the watermark to its end
// and deletes its proposal, keeping the report. It never touches the live
// store. A *FollowUpError means the discard is recorded.
func Discard(dreamsDir string, m Meta) (Meta, error) {
	if !ValidID(m.ID) {
		return m, fmt.Errorf("dream: discard: invalid id %q", m.ID)
	}
	release, err := lockDreams(dreamsDir)
	if err != nil {
		return m, fmt.Errorf("dream %s: discard: %w", m.ID, err)
	}
	defer func() { _ = release() }() // see apply

	cur, err := Load(dreamsDir, m.ID)
	if err != nil {
		return m, err
	}
	if cur.State != Pending {
		return cur, fmt.Errorf("dream %s is %s, not pending", cur.ID, cur.State)
	}
	discarded := cur
	discarded.State = Discarded
	if err := Save(dreamsDir, discarded); err != nil {
		return cur, err
	}
	var follow []error
	if err := SetWatermark(dreamsDir, discarded.EndedAt); err != nil {
		follow = append(follow, err)
	}
	if err := os.RemoveAll(filepath.Join(dreamsDir, discarded.ID, proposedDir)); err != nil {
		follow = append(follow, fmt.Errorf("delete the proposal: %w", err))
	}
	if len(follow) > 0 {
		return discarded, &FollowUpError{ID: discarded.ID, Err: errors.Join(follow...)}
	}
	return discarded, nil
}

// swap puts the tree at from in place at live and moves the store it
// replaces to to, which must not exist. A missing from leaves live absent
// (the store did not exist before the apply); a missing live leaves to
// absent. A symlinked live keeps its link: the swap happens at the target.
// Each failure leaves a complete store at live (the old one, unless the
// error says otherwise and where each store is). A *leftoverError means the
// swap took effect.
func pathExists(p string) (bool, error) {
	_, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

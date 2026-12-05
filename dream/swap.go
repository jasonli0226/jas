package dream

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// swap puts the tree at from in place at live and moves the store it
// replaces to to, which must not exist. A missing from leaves live absent
// (the store did not exist before the apply); a missing live leaves to
// absent. A symlinked live keeps its link: the swap happens at the target.
// Each failure leaves a complete store at live (the old one, unless the
// error says otherwise and where each store is). A *leftoverError means the
// swap took effect.
func swap(ops fsOps, live, from, to, id string, tags swapTags) error {
	if ok, err := pathExists(to); err != nil || ok {
		if err != nil {
			return err
		}
		return fmt.Errorf("%s already exists; move it away first", to)
	}
	hasFrom, err := pathExists(from)
	if err != nil {
		return err
	}
	fi, err := os.Lstat(live)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !hasFrom {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(live), newDirMode); err != nil {
			return err
		}
		// Fails: live is still absent and from untouched.
		return ops.rename(from, live)
	case err != nil:
		return err
	case fi.Mode()&fs.ModeSymlink != 0:
		target, err := filepath.EvalSymlinks(live)
		if err != nil {
			return fmt.Errorf("memory %s is a link to a missing folder: %w", live, err)
		}
		if !hasFrom {
			return fmt.Errorf("memory %s is a link; remove the store at %s yourself", live, target)
		}
		return swapAtTarget(ops, target, from, to, id, tags)
	case !fi.IsDir():
		return fmt.Errorf("memory %s is not a folder", live)
	}
	if !hasFrom {
		// Fails: nothing moved.
		return ops.rename(live, to)
	}
	return swapDir(ops, live, from, to)
}

// swapDir swaps plain folders on one file system with two renames.
func swapDir(ops fsOps, live, from, to string) error {
	// Fails: nothing moved.
	if err := ops.rename(live, to); err != nil {
		return err
	}
	// Fails: put the old store back; only if that fails too is live missing,
	// and the error names where the old store is.
	if err := ops.rename(from, live); err != nil {
		if rbErr := ops.rename(to, live); rbErr != nil {
			return fmt.Errorf("%w; putting the old store back failed (%v): it is at %s, move it to %s",
				err, rbErr, to, live)
		}
		return fmt.Errorf("%w (the old store is back in place)", err)
	}
	return nil
}

// swapAtTarget swaps the folder a symlinked store points at, leaving the
// link alone. The incoming tree is copied beside the target first, since the
// target may sit on another file system.
func swapAtTarget(ops fsOps, target, from, to, id string, tags swapTags) error {
	stage, old := target+tags.stage+id, target+tags.old+id
	if ok, err := pathExists(old); err != nil || ok {
		if err != nil {
			return err
		}
		return fmt.Errorf("%s exists from an earlier attempt and may hold your old store; move it away first", old)
	}
	// A copy would drop links and special files, and from is deleted after
	// the swap: refuse up front, nothing changed.
	if err := checkPlainTree(from); err != nil {
		return err
	}
	// stage only ever holds a copy of a store kept elsewhere; a leftover one
	// is safe to drop.
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	// Fails (or the copy differs): target untouched.
	if err := ops.copyTree(from, stage); err != nil {
		return errors.Join(err, cleanup(stage))
	}
	if err := sameTree(from, stage); err != nil {
		return errors.Join(err, cleanup(stage))
	}
	// Fails: target untouched.
	if err := ops.rename(target, old); err != nil {
		return errors.Join(err, cleanup(stage))
	}
	// Fails: put the old store back.
	if err := ops.rename(stage, target); err != nil {
		if rbErr := ops.rename(old, target); rbErr != nil {
			return fmt.Errorf("%w; putting the old store back failed (%v): it is at %s, move it to %s",
				err, rbErr, old, target)
		}
		return errors.Join(fmt.Errorf("%w (the old store is back in place)", err), cleanup(stage))
	}
	// Fails: the new store is live and the old one complete at old; reverse
	// both renames so the record (not yet saved) and the store agree.
	if err := moveTree(ops, old, to); err != nil && !isLeftover(err) {
		return reverseTargetSwap(ops, target, stage, old, err)
	} else if err != nil {
		return errors.Join(err, leftover(ops, from))
	}
	return leftover(ops, from)
}

// reverseTargetSwap undoes a target swap whose old store could not be moved
// into the dream folder.
func reverseTargetSwap(ops fsOps, target, stage, old string, cause error) error {
	if err := ops.rename(target, stage); err != nil {
		return fmt.Errorf("%w; reversing failed (%v): the new store is live and the old store is at %s",
			cause, err, old)
	}
	if err := ops.rename(old, target); err != nil {
		return fmt.Errorf("%w; reversing failed (%v): the old store is at %s and the new one at %s; move the old one to %s",
			cause, err, old, stage, target)
	}
	return errors.Join(fmt.Errorf("%w (the old store is back in place)", cause), cleanup(stage))
}

// moveTree renames src to dst, falling back to copy, verify and remove when
// the rename fails (across file systems). On error dst does not exist and
// src is intact, unless the error is a *leftoverError: then dst is complete
// and only removing src failed.
func moveTree(ops fsOps, src, dst string) error {
	if err := ops.rename(src, dst); err == nil {
		return nil
	}
	// A copy would drop links and special files before src is deleted.
	if err := checkPlainTree(src); err != nil {
		return err
	}
	if err := ops.copyTree(src, dst); err != nil {
		return errors.Join(fmt.Errorf("move %s to %s: %w", src, dst, err), cleanup(dst))
	}
	if err := sameTree(src, dst); err != nil {
		return errors.Join(err, cleanup(dst))
	}
	return leftover(ops, src)
}

// sameTree refuses a copy whose files differ from its source's.
func sameTree(src, dst string) error {
	want, err := HashTree(src)
	if err != nil {
		return err
	}
	got, err := HashTree(dst)
	if err != nil {
		return err
	}
	if changed := ChangedPaths(want, got); len(changed) > 0 {
		return fmt.Errorf("copy %s to %s differs (%s)", src, dst, strings.Join(changed, ", "))
	}
	return nil
}

// leftover deletes a copy no longer needed; failing to is not fatal.
func leftover(ops fsOps, path string) error {
	if err := ops.removeAll(path); err != nil {
		return &leftoverError{err: fmt.Errorf("delete leftover %s: %w", path, err)}
	}
	return nil
}

// clearCopy deletes a leftover copy of the live store after a swap.
func clearCopy(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("delete leftover copy %s: %w", path, err)
	}
	return nil
}

// cleanup deletes a partial copy after a failed step, for errors.Join.
func cleanup(path string) error {
	if err := os.RemoveAll(path); err != nil {
		return fmt.Errorf("delete partial copy %s: %w", path, err)
	}
	return nil
}

func isLeftover(err error) bool {
	var lo *leftoverError
	return errors.As(err, &lo)
}

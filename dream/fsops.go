package dream

import (
	"fmt"
	"os"
	"strings"
)

// StaleError refuses an apply because the live store changed after the dream
// started.
type StaleError struct{ Paths []string }

func (e *StaleError) Error() string {
	return fmt.Sprintf("memory changed since the dream started (%s); re-run jas dream",
		strings.Join(e.Paths, ", "))
}

// PrunedError refuses an undo because the dream's old store is gone.
type PrunedError struct{ ID string }

func (e *PrunedError) Error() string {
	return fmt.Sprintf("dream %s was pruned; only the newest %d dreams keep their old store", e.ID, KeepDreams)
}

// FollowUpError means the apply, undo or discard took effect and is saved,
// but a later step (moving the watermark, deleting a copy) failed. The
// returned Meta is the new record.
type FollowUpError struct {
	ID  string
	Err error
}

func (e *FollowUpError) Error() string {
	return fmt.Sprintf("dream %s: done, but %v", e.ID, e.Err)
}

func (e *FollowUpError) Unwrap() error { return e.Err }

// leftoverError reports copies a finished swap could not delete. The swap
// itself took effect.
type leftoverError struct{ err error }

func (e *leftoverError) Error() string { return e.err.Error() }
func (e *leftoverError) Unwrap() error { return e.err }

// fsOps are the file operations a swap uses; tests replace them to inject
// failures.
type fsOps struct {
	rename    func(oldpath, newpath string) error
	copyTree  func(src, dst string) error
	save      func(dreamsDir string, m Meta) error
	removeAll func(path string) error
}

var osOps = fsOps{rename: os.Rename, copyTree: copyPlainTree, save: Save, removeAll: os.RemoveAll}

type swapTags struct{ stage, old string }

// lockDreams takes the profile-level lock that keeps applies, undos and
// discards from interleaving.

package core

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// This file holds the executor's write-target plumbing: path resolution,
// protected-path refusal, profile-memory guards, and the PostWrite check with
// its pre-image snapshot and rollback (scenario edit_check). exec.go runs the
// calls; these helpers decide whether a write may run at all.

// preImage is a write target's state before the call: its content and mode,
// or existed false for a file the call creates.
type preImage struct {
	path    string
	content []byte
	mode    fs.FileMode
	existed bool
}

// writeTarget returns the resolved path of a write or edit call, or false
// for any other call or a path that does not resolve.
func (r *run) writeTarget(s *slot) (string, bool) {
	if s.call.Name != "write" && s.call.Name != "edit" {
		return "", false
	}
	var a struct{ Path string }
	if json.Unmarshal(s.call.Input, &a) != nil || a.Path == "" {
		return "", false
	}
	full, err := r.e.Policy.Resolve(a.Path)
	return full, err == nil
}

// refuseProtected settles s as denied, before the gate, when it is a write
// or edit to a path in Policy.Protect, and reports true.
func (r *run) refuseProtected(s *slot) bool {
	full, ok := r.writeTarget(s)
	if !ok {
		return false
	}
	rule, hit := r.e.Policy.ProtectedBy(full)
	if !hit {
		return false
	}
	rel, _ := r.e.Policy.RelPath(full)
	r.noteLogErr(r.e.Log.Append(EvProtectDenied, map[string]any{
		"call_id": s.call.ToolUseID, "tool": s.call.Name, "path": rel, "rule": rule.Glob,
	}))
	s.settle(Result{Output: ProtectMessage(rel, rule), IsError: true}, statusDenied)
	return true
}

// profileWrite reports whether s is a write or edit that lands in the active
// profile's skills or memory directory, or in any profile directory under the
// jas home (JasHome): always put to the user.
func (r *run) profileWrite(s *slot) bool {
	full, ok := r.writeTarget(s)
	return ok && r.e.Policy.InProfileHome(full)
}

// refuseMemoryWrite runs Executor.WritePrecheck, then Executor.WriteGuard
// on a write or edit into the profile memory, against the whole file the
// call would leave. It settles s and reports true when the call is refused:
// a check said no, or the change could not be previewed. A cancelled
// preview settles s cancelled.
func (r *run) refuseMemoryWrite(ctx context.Context, s *slot) bool {
	guard, precheck := r.e.WriteGuard, r.e.WritePrecheck
	if guard == nil && precheck == nil {
		return false
	}
	full, ok := r.writeTarget(s)
	if !ok {
		return false
	}
	// The precheck runs before the memory-lift check: with memory off the
	// lift is gone but the chat still publishes a guard that refuses
	// writes into the profile memory outright, and the precheck itself
	// ignores paths outside it.
	if precheck != nil {
		if err := precheck(s.call.Name, full); err != nil {
			s.settle(Result{Output: err.Error(), IsError: true}, statusError)
			return true
		}
	}
	if !(r.e.GuardAllWrites || r.e.Policy.InProfileMemory(full)) {
		return false
	}
	refuse := func(msg string) bool {
		s.settle(Result{Output: msg, IsError: true}, statusError)
		return true
	}
	if guard == nil {
		return false
	}
	p, ok := s.tool.(Previewer)
	if !ok {
		return refuse("memory write could not be checked: " + s.call.Name + " cannot preview")
	}
	change, err := p.Preview(ctx, r.e.Policy, s.call.Input)
	switch {
	case ctx.Err() != nil:
		s.settle(Result{Output: cancelledOutput, IsError: true}, statusCancelled)
		return true
	case err != nil:
		return refuse("memory write could not be checked: " + err.Error())
	case change == nil: // binary content, or an old file too large to diff
		return refuse("memory write could not be checked: no preview of the change")
	}
	_, statErr := os.Stat(full)
	if err := guard(s.call.Name, full, statErr == nil, change.New); err != nil {
		return refuse(err.Error())
	}
	return false
}

// snapshot reads the pre-image of a write or edit when Executor.PostWrite is
// set. It reports false when there is nothing to check or the old file could
// not be read (no rollback is possible, so the check is skipped).
func (r *run) snapshot(s *slot) (preImage, bool) {
	if r.e.PostWrite == nil {
		return preImage{}, false
	}
	full, ok := r.writeTarget(s)
	if !ok {
		return preImage{}, false
	}
	pre := preImage{path: full}
	fi, err := os.Stat(full)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return pre, true
	case err != nil || !fi.Mode().IsRegular():
		return preImage{}, false
	}
	b, err := os.ReadFile(full)
	if err != nil {
		return preImage{}, false
	}
	pre.content, pre.mode, pre.existed = b, fi.Mode().Perm(), true
	return pre, true
}

// postWrite runs Executor.PostWrite on a write that landed. On failure it
// rolls the file back to pre, settles s as an error and reports false.
func (r *run) postWrite(ctx context.Context, s *slot, pre preImage) bool {
	err := r.e.PostWrite(ctx, r.e.Policy, pre.path)
	if err == nil {
		return true
	}
	msg, status := err.Error(), statusError
	if ctx.Err() != nil {
		msg, status = cancelledOutput, statusCancelled
	}
	if rerr := pre.restore(); rerr != nil {
		msg += "\nrollback failed: " + rerr.Error()
	}
	s.settle(Result{Output: msg, IsError: true}, status)
	return false
}

// restore puts the pre-image back: the old content and mode through a temp
// file renamed over the target, or removal of a file the call created.
// (tools' atomicWrite cannot be reused: tools imports core.)
func (p preImage) restore() error {
	if !p.existed {
		return os.Remove(p.path)
	}
	tmp, err := os.CreateTemp(filepath.Dir(p.path), ".jas-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // a no-op after the rename
	_, err = tmp.Write(p.content)
	if err == nil {
		err = tmp.Chmod(p.mode)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), p.path)
}

package core

import (
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// A passing test or a clean status after each edit is progress, not a
// repeat: an ok result counts only against calls since the last edit.
func TestStuck_PassingRunsAfterEditsAreProgress(t *testing.T) {
	for _, c := range []struct{ args, out string }{
		{goTest, "ok  \tpkg\t0.3s"},
		{`{"command":"git status --short"}`, " M a.go"},
		{`{"command":"go build ./..."}`, ""},
	} {
		d := &stuckDetector{}
		for i := 0; i < 6; i++ {
			v := d.see(batch{}.add("edit", `{"path":"a.go"}`, "edited a.go", statusOK).add("shell", c.args, c.out, statusOK))
			assert.Eq(t, v, stuckVerdict{})
		}
	}
}

// The same failure after each edit still repeats: the edits did not change
// the outcome.
func TestStuck_FailingAfterEditsStillRepeats(t *testing.T) {
	d := &stuckDetector{}
	var v stuckVerdict
	for i := 0; i < 3; i++ {
		v = d.see(batch{}.add("edit", `{"path":"a.go"}`, "edited a.go", statusOK).add("shell", goTest, "FAIL TestX", statusError))
	}
	assert.Eq(t, v.Kind, stuckKindRepeat)
	assert.Eq(t, v.Count, 3)
}

// Without an edit in between, the same ok result still repeats.
func TestStuck_OkRepeatsWithoutEdits(t *testing.T) {
	d := &stuckDetector{}
	var v stuckVerdict
	for i := 0; i < 3; i++ {
		v = d.see(batch{}.add("shell", `{"command":"git status"}`, "clean", statusOK))
	}
	assert.Eq(t, v.Count, 3)
}

// The denial note does not blame policy: the chat's approval "no" is a
// denial too.
func TestStuck_DenialNoteIsNeutral(t *testing.T) {
	d := &stuckDetector{}
	var v stuckVerdict
	for i := 0; i < 3; i++ {
		v = d.see(batch{}.add("write", `{"path":"a"}`, "denied: the user did not approve this call", statusDenied))
	}
	assert.Contains(t, v.Note, "were denied")
	assert.NotContains(t, v.Note, "by policy")
}

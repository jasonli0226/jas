package core

import (
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// A successful result never counts as a repeat: polling a background task
// or re-checking status while waiting is legitimate, and so is a passing
// test after each edit.
func TestStuck_OkResultsNeverRepeat(t *testing.T) {
	for _, c := range []struct{ tool, args, out string }{
		{"task_output", `{"id":1}`, "still running"},
		{"shell", `{"command":"git status --short"}`, " M a.go"},
		{"shell", goTest, "ok  \tpkg\t0.3s"},
		{"read", `{"path":"a.go"}`, readUnchangedPrefix + "a.go 1 turn ago"},
	} {
		d := &stuckDetector{}
		for i := 0; i < 6; i++ {
			assert.Eq(t, d.see(batch{}.add(c.tool, c.args, c.out, statusOK)), stuckVerdict{})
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

package core

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
)

// batch is one tool batch for observe: calls, their results and statuses.
type batch struct {
	calls, results []providers.ContentBlock
	statuses       []string
}

var callSeq int

// add appends one call with its result to b.
func (b batch) add(tool, args, output, status string) batch {
	callSeq++
	id := fmt.Sprintf("c%d", callSeq)
	b.calls = append(b.calls, providers.ContentBlock{Type: providers.BlockToolUse, ToolUseID: id, Name: tool, Input: json.RawMessage(args)})
	b.results = append(b.results, providers.ContentBlock{Type: providers.BlockToolResult, ToolUseID: id, Text: output, IsError: status != statusOK})
	b.statuses = append(b.statuses, status)
	return b
}

func (d *stuckDetector) see(b batch) stuckVerdict { return d.observe(b.calls, b.results, b.statuses) }

const goTest = `{"command":"go test ./..."}`

func TestStuck_RepeatNoteThenStop(t *testing.T) {
	d := &stuckDetector{}
	var got []stuckVerdict
	for i := 0; i < 5; i++ {
		out := fmt.Sprintf("--- FAIL: TestX (0.%d1s)\nFAIL", i)
		got = append(got, d.see(batch{}.add("shell", goTest, out, statusError)))
	}
	assert.Eq(t, got[0], stuckVerdict{})
	assert.Eq(t, got[1], stuckVerdict{})
	assert.Eq(t, got[2].Kind, "repeat")
	assert.Eq(t, got[2].Count, 3)
	assert.Contains(t, got[2].Note, "go test ./...")
	assert.Eq(t, got[2].Stop, "")
	assert.Eq(t, got[3], stuckVerdict{})
	assert.Eq(t, got[4].Stop, `stuck: shell "go test ./..." repeated 5 times with the same result`)
}

// The same call with a different result is progress.
func TestStuck_ChangedResultIsProgress(t *testing.T) {
	d := &stuckDetector{}
	for i := 0; i < 6; i++ {
		out := "FAIL TestA"
		if i%2 == 1 {
			out = "FAIL TestB"
		}
		if v := d.see(batch{}.add("shell", goTest, out+fmt.Sprint(i), statusError)); v != (stuckVerdict{}) && i < 4 {
			t.Fatalf("batch %d: %+v", i, v)
		}
	}
	d = &stuckDetector{}
	for i := 0; i < 6; i++ {
		v := d.see(batch{}.add("shell", goTest, []string{"FAIL TestA", "FAIL TestB", "FAIL TestC"}[i%3], statusError))
		assert.Eq(t, v.Stop, "")
		if i < 4 {
			assert.Eq(t, v.Note, "")
		}
	}
}

// A read answered with a dedup note counts as the same result as the read
// it stands for.
func TestStuck_DedupNoteIsSameResult(t *testing.T) {
	d := &stuckDetector{}
	args := `{"path":"a.go"}`
	assert.Eq(t, d.see(batch{}.add("read", args, "package a\n", statusOK)), stuckVerdict{})
	assert.Eq(t, d.see(batch{}.add("read", args, readUnchangedPrefix+"a.go 1 turn ago", statusOK)), stuckVerdict{})
	v := d.see(batch{}.add("read", args, readUnchangedPrefix+"a.go 2 turns ago", statusOK))
	assert.Eq(t, v.Kind, "repeat")
	assert.Eq(t, v.Count, 3)
}

// Repeats are totals per call across the message, not a streak.
func TestStuck_RepeatsCountedAcrossInterleaving(t *testing.T) {
	d := &stuckDetector{}
	a, b := `{"command":"make a"}`, `{"command":"make b"}`
	for _, args := range []string{a, b, a, b} {
		assert.Eq(t, d.see(batch{}.add("shell", args, "same", statusError)), stuckVerdict{})
	}
	v := d.see(batch{}.add("shell", a, "same", statusError))
	assert.Eq(t, v.Count, 3)
	assert.Contains(t, v.Note, "make a")
}

func TestStuck_DenyStreak(t *testing.T) {
	d := &stuckDetector{}
	deny := func(i int) stuckVerdict {
		return d.see(batch{}.add("read", fmt.Sprintf(`{"path":"/x/%d"}`, i), "denied by policy: x", statusDenied))
	}
	assert.Eq(t, deny(1), stuckVerdict{})
	assert.Eq(t, deny(2), stuckVerdict{})
	v := deny(3)
	assert.Eq(t, v.Kind, "denied")
	assert.Eq(t, v.Count, 3)
	assert.Contains(t, v.Note, "3 calls in a row were denied")
	// Any other result resets the streak.
	assert.Eq(t, d.see(batch{}.add("ls", `{"path":"."}`, "a.go", statusOK)), stuckVerdict{})
	for i := 4; i <= 5; i++ {
		assert.Eq(t, deny(i), stuckVerdict{})
	}
	assert.Eq(t, deny(6).Count, 3) // a new streak gets its own note
	assert.Eq(t, deny(7), stuckVerdict{})
	assert.Eq(t, deny(8), stuckVerdict{})
	assert.Eq(t, deny(9).Stop, "stuck: 6 denied calls in a row")
}

// One batch crossing both thresholds gets the note; the stop waits for the
// next batch that adds to the same count.
func TestStuck_BatchCrossingBothGivesNoteFirst(t *testing.T) {
	d := &stuckDetector{}
	var b batch
	for i := 0; i < 6; i++ {
		b = b.add("read", fmt.Sprintf(`{"path":"/x/%d"}`, i), "denied by policy: x", statusDenied)
	}
	v := d.see(b)
	assert.Eq(t, v.Kind, "denied")
	assert.Eq(t, v.Stop, "")
	v = d.see(batch{}.add("read", `{"path":"/y"}`, "denied by policy: y", statusDenied))
	assert.Eq(t, v.Stop, "stuck: 7 denied calls in a row")
}

// A deferred stop is dropped when the next batch breaks the streak.
func TestStuck_DeferredStopCancelledByProgress(t *testing.T) {
	d := &stuckDetector{}
	var b batch
	for i := 0; i < 6; i++ {
		b = b.add("read", fmt.Sprintf(`{"path":"/x/%d"}`, i), "denied by policy: x", statusDenied)
	}
	d.see(b)
	assert.Eq(t, d.see(batch{}.add("ls", `{"path":"."}`, "a.go", statusOK)), stuckVerdict{})
	assert.Eq(t, d.see(batch{}.add("read", `{"path":"/y"}`, "denied by policy: y", statusDenied)), stuckVerdict{})
}

// The stop reason names the call by its first argument, clipped.
func TestStuck_ReasonClipsLongCommand(t *testing.T) {
	d := &stuckDetector{}
	args, _ := json.Marshal(map[string]string{"command": strings.Repeat("x", 200)})
	var v stuckVerdict
	for i := 0; i < 5; i++ {
		v = d.see(batch{}.add("shell", string(args), "same", statusError))
	}
	assert.Eq(t, len(v.Stop) < 160, true)
}

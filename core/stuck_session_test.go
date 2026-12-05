package core_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers/fake"
)

// missingRead fails the same way every time: a repeat with the same result.
var missingRead = fake.Call{Name: "read", Args: `{"path":"missing.txt"}`}

// repeatTurns calls missingRead n times, one per turn, then answers.
func repeatTurns(n int) []fake.Turn {
	turns := make([]fake.Turn, 0, n+1)
	for i := 0; i < n; i++ {
		turns = append(turns, fake.Turn{Calls: []fake.Call{missingRead}})
	}
	return append(turns, fake.Turn{Text: "done"})
}

// The third identical failing call gets a note in its tool results, logged
// as loop_note (#333).
func TestRun_LoopNoteAppended(t *testing.T) {
	r := newRig(t, repeatTurns(3))
	r.cfg.LoopStop = true
	sum, err := core.Run(context.Background(), r.cfg)
	assert.NoErr(t, err)
	assert.Eq(t, sum.Final, "done")
	assert.Contains(t, lastText(r.prov.Requests[3].Messages), "same result")
	assert.NotContains(t, lastText(r.prov.Requests[2].Messages), "same result")
	notes := eventsOf(r.events(t), "loop_note")
	assert.Eq(t, len(notes), 1)
	assert.Eq(t, notes[0]["kind"], "repeat")
	assert.Eq(t, notes[0]["count"].(float64), 3)
	assert.Contains(t, notes[0]["text"].(string), "missing.txt")
}

func TestRun_NoLoopNoteWhenOff(t *testing.T) {
	r := newRig(t, repeatTurns(3))
	_, err := core.Run(context.Background(), r.cfg)
	assert.NoErr(t, err)
	assert.Eq(t, len(eventsOf(r.events(t), "loop_note")), 0)
	assert.NotContains(t, lastText(r.prov.Requests[3].Messages), "same result")
}

// A replayed log rebuilds the note into the same tool-results message, so a
// resumed session sends the same prompt prefix.
func TestReplay_LoopNote(t *testing.T) {
	r := newRig(t, repeatTurns(3))
	r.cfg.LoopStop = true
	sum, err := core.Run(context.Background(), r.cfg)
	assert.NoErr(t, err)
	st, err := core.Replay(r.logPath)
	assert.NoErr(t, err)
	want, _ := json.Marshal(sum.Messages)
	got, _ := json.Marshal(st.Messages)
	assert.Eq(t, string(got), string(want))
}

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

// deniedRead is refused by policy every time.
var deniedRead = fake.Call{Name: "read", Args: `{"path":"../outside"}`}

// denyTurns makes n turns of three denied reads each.
func denyTurns(n int) []fake.Turn {
	var turns []fake.Turn
	for i := 0; i < n; i++ {
		turns = append(turns, fake.Turn{Calls: []fake.Call{deniedRead, deniedRead, deniedRead}})
	}
	return turns
}

// Six denials in a row, the note having gone out after three, end the
// message as stuck: with WrapUp, one last request with tools off (#340).
func TestRun_StuckWrapUp(t *testing.T) {
	r := newRig(t, append(denyTurns(2), fake.Turn{Text: "blocked by policy"}))
	r.cfg.LoopStop, r.cfg.WrapUp = true, true
	sum, err := core.Run(context.Background(), r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitTurnCap)
	assert.Eq(t, sum.Final, "blocked by policy")
	assert.Eq(t, len(r.prov.Requests), 3)
	last := r.prov.Requests[2]
	assert.Eq(t, last.ToolChoice, "none")
	assert.Contains(t, lastText(last.Messages), "what blocked you")
	evs := r.events(t)
	wraps := eventsOf(evs, "wrap_up")
	assert.Eq(t, len(wraps), 1)
	assert.Eq(t, wraps[0]["reason"], "stuck")
	ended := eventsOf(evs, "turn_ended")
	assert.Eq(t, ended[0]["status"], "turn_cap")
	assert.Eq(t, ended[0]["reason"], "stuck: 6 denied calls in a row")
}

// Without WrapUp the stop sends no further request.
func TestRun_StuckNoWrapUp(t *testing.T) {
	r := newRig(t, append(denyTurns(2), fake.Turn{Text: "never sent"}))
	r.cfg.LoopStop = true
	_, err := core.Run(context.Background(), r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitTurnCap)
	assert.Eq(t, len(r.prov.Requests), 2)
	ended := eventsOf(r.events(t), "turn_ended")
	assert.Eq(t, ended[0]["reason"], "stuck: 6 denied calls in a row")
}

// A stop that lands on the last allowed turn is one stuck wrap-up, not a
// turn-cap one.
func TestRun_StuckOnLastTurn(t *testing.T) {
	r := newRig(t, append(denyTurns(2), fake.Turn{Text: "gave up"}))
	r.cfg.LoopStop, r.cfg.WrapUp, r.cfg.MaxTurns = true, true, 3
	_, err := core.Run(context.Background(), r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitTurnCap)
	wraps := eventsOf(r.events(t), "wrap_up")
	assert.Eq(t, len(wraps), 1)
	assert.Eq(t, wraps[0]["reason"], "stuck")
	ended := eventsOf(r.events(t), "turn_ended")
	assert.Eq(t, ended[0]["reason"], "stuck: 6 denied calls in a row")
}

// A stuck tool call in the wrap-up reply is not run.
func TestRun_StuckWrapUpToolCallNotRun(t *testing.T) {
	r := newRig(t, append(denyTurns(2), fake.Turn{Calls: []fake.Call{lsCall}}))
	r.cfg.LoopStop, r.cfg.WrapUp = true, true
	_, err := core.Run(context.Background(), r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitTurnCap)
	results := eventsOf(r.events(t), "tool_result")
	assert.Eq(t, results[len(results)-1]["status"], "not_run")
	ended := eventsOf(r.events(t), "turn_ended")
	assert.Eq(t, ended[0]["reason"], "stuck: 6 denied calls in a row")
}

// Counters start fresh with each user message.
func TestSession_StuckResetsPerMessage(t *testing.T) {
	turns := append(denyTurns(2), fake.Turn{Calls: []fake.Call{deniedRead, deniedRead}}, fake.Turn{Text: "ok"})
	r := newRig(t, turns)
	sc := r.sessionConfig()
	sc.LoopStop = true
	s, err := core.NewSession(sc)
	assert.NoErr(t, err)
	ctx := context.Background()
	res := send(t, s, ctx, "first")
	assert.Eq(t, res.Status, "turn_cap")
	res = send(t, s, ctx, "second")
	assert.Eq(t, res.Status, "ok")
	assert.Eq(t, len(eventsOf(r.events(t), "loop_note")), 1)
}

// A steering message is new direction: it clears a pending stop, so the
// model answers it instead of being cut off.
func TestSession_SteeringClearsPendingStop(t *testing.T) {
	turns := append(denyTurns(2), fake.Turn{Text: "trying X"})
	r := newRig(t, turns)
	sc := r.sessionConfig()
	sc.LoopStop = true
	s, err := core.NewSession(sc)
	assert.NoErr(t, err)
	r.prov.Turns[1].OnEmit = func() { s.Steer("try X instead") }
	res := send(t, s, context.Background(), "go")
	assert.Eq(t, res.Status, "ok")
	assert.Eq(t, res.Final, "trying X")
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

package tui

import (
	"errors"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers/fake"
)

// TestTurnEnd_ScenarioCheckTurn: with scenario_check turn, a turn that
// changed files runs the check; a failure goes to the model as the next
// user message once, and the fix turn's own failure is not sent again.
func TestTurnEnd_ScenarioCheckTurn(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "done"}, fake.Turn{Text: "fixed"}, fake.Turn{Text: "never"})
	b.checkMode = "turn"
	b.keepTouched = true
	b.wrote.Store(true)
	b.check = &CheckOutcome{Cmd: "go test ./...", ExitCode: 1, Tail: "FAIL"}
	c := newTestChat(t, b)
	c.submit("hi")
	c.pump() // the user's turn; its check fails and the fix turn starts
	assert.Eq(t, b.checkCalls.Load(), 1)
	if !c.m.running() {
		t.Fatal("the failure was not sent to the model")
	}
	c.pump() // the fix turn; its check fails again
	assert.Eq(t, b.checkCalls.Load(), 2)
	assert.Eq(t, c.m.running(), false)
	assert.Eq(t, len(b.prov.Requests), 2)
	want := core.CheckFixMessage("go test ./...", core.CheckResult{ExitCode: 1, Output: "FAIL"}, nil)
	assert.Contains(t, requestText(b.prov.Requests[1]), want)
	assert.Contains(t, c.printedText(), "check failed: go test ./... (exit 1)")
	if c.m.ask == nil {
		t.Fatal("the fix turn's failure was not offered")
	}
	assert.Contains(t, c.m.ask.prompt, "send the output to the model? [y/N]")
	assert.Eq(t, c.m.bells, 0)
	c.submit("") // decline the offer
	assert.Eq(t, len(b.prov.Requests), 2)

	// The owner's next turn may auto-send again: once per user turn.
	c.submit("again")
	c.pump()
	assert.Eq(t, b.checkCalls.Load(), 3)
	assert.Eq(t, c.m.running(), true)
	c.pump()
	assert.Eq(t, len(b.prov.Requests), 4)
}

func TestTurnEnd_ScenarioCheckOff(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "done"})
	b.wrote.Store(true)
	b.check = &CheckOutcome{Cmd: "go test ./...", ExitCode: 1}
	c := newTestChat(t, b)
	c.submit("hi")
	c.pump()
	assert.Eq(t, b.checkCalls.Load(), 0)
	assert.Eq(t, len(b.prov.Requests), 1)
}

func TestTurnEnd_ScenarioCheckUntouched(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "done"})
	b.checkMode = "turn"
	b.check = &CheckOutcome{Cmd: "go test ./...", ExitCode: 1}
	c := newTestChat(t, b)
	c.submit("hi")
	c.pump()
	assert.Eq(t, b.checkCalls.Load(), 0)
	assert.Eq(t, b.takes.Load(), 1)
	assert.Eq(t, len(b.prov.Requests), 1)
}

func TestTurnEnd_ScenarioCheckPasses(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "done"})
	b.checkMode = "turn"
	b.wrote.Store(true)
	b.check = &CheckOutcome{Cmd: "go test ./..."}
	c := newTestChat(t, b)
	c.submit("hi")
	c.pump()
	assert.Eq(t, b.checkCalls.Load(), 1)
	assert.Contains(t, c.printedText(), "check passed: go test ./...")
	assert.Eq(t, len(b.prov.Requests), 1)
	assert.Eq(t, c.m.running(), false)
}

// A turn that wrote files but ended non-ok still drains the changed-files
// flag, so the next turn (no writes, ok) does not run the check for it.
func TestTurnEnd_TouchedDrainedOnNonOkTurn(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Err: errors.New("boom")}, fake.Turn{Text: "done"})
	b.checkMode = "turn"
	b.wrote.Store(true)
	b.check = &CheckOutcome{Cmd: "go test ./..."}
	c := newTestChat(t, b)
	c.submit("one")
	c.pump()
	assert.Eq(t, b.checkCalls.Load(), 0)
	c.submit("two")
	c.pump()
	assert.Eq(t, b.checkCalls.Load(), 0)
	assert.Eq(t, len(b.prov.Requests), 2)
}

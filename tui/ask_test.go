package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
)

func (c *testChat) pumpAsk() {
	c.t.Helper()
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(askMsg); return ok })
}

// A question waits for the running turn, takes the input, and gives the
// owner's draft back once answered.
func TestAsk_WaitsForTurnAndRestoresDraft(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.m.run = &activeRun{cancel: func() {}, done: make(chan struct{})}
	c.typeText("half a thought")
	got := make(chan string, 1)
	go c.m.send(askMsg{prompt: "trust this project?", reply: got})
	c.pumpAsk()
	assert.Eq(t, c.m.ask == nil, true)
	c.update(runDoneMsg{gen: c.m.gen, res: core.TurnResult{Status: "ok"}})
	if c.m.ask == nil {
		t.Fatal("question not opened after the turn ended")
	}
	assert.Eq(t, c.m.input.Value(), "")
	c.submit("y")
	assert.Eq(t, <-got, "y")
	assert.Eq(t, c.m.ask == nil, true)
	assert.Contains(t, c.m.input.Value(), "half a thought")
}

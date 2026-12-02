package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jasonli0226/jas-agent/core"
)

// researcherPromptIdle is how long the owner must not have pressed a key
// before a researcher's prompt takes the (empty) input box.
const researcherPromptIdle = 1500 * time.Millisecond

// parkedTickMsg re-checks the parked researcher prompts once the owner may
// have stopped typing.
type parkedTickMsg struct{}

// approvalGoneMsg withdraws a parked or open researcher prompt whose call
// ended (ctx done).
type approvalGoneMsg struct{ reply chan<- string }

// taskGate is a researcher's gate: Gate's level and always grants, but its
// prompts are parked with the chat instead of taking Gate.ask, so a waiting
// researcher never blocks a main-turn approval.
type taskGate struct {
	g       *Gate
	id      int
	waiting func(bool)
}

var _ core.Gate = (*taskGate)(nil)

// ForTask is the gate for researcher id: same level and always grants as g,
// but a prompt is parked with the chat instead of taking g.ask. waiting
// (nil: none) is told when a prompt starts and stops waiting for an answer.
func (g *Gate) ForTask(id int, waiting func(bool)) core.Gate {
	if waiting == nil {
		waiting = func(bool) {}
	}
	return &taskGate{g: g, id: id, waiting: waiting}
}

// Allow implements core.Gate. The chat opens the prompt once no main turn
// runs and no other prompt is open; on ctx done the prompt is withdrawn.
func (t *taskGate) Allow(ctx context.Context, tl core.Tool, args json.RawMessage, preview func() *core.Diff) (core.Decision, error) {
	if t.g.covered(tl, args) {
		return core.AutoGranted, nil
	}
	msg, reply := t.g.approval(tl, args, preview)
	msg.prompt = fmt.Sprintf("[research#%d] %s", t.id, msg.prompt)
	msg.task = t.id
	t.waiting(true)
	defer t.waiting(false)
	t.g.send(msg)
	select {
	case <-ctx.Done():
		t.g.send(approvalGoneMsg{reply: reply})
		return core.Denied, ctx.Err()
	case text := <-reply:
		return t.g.decide(tl, args, text), nil
	}
}

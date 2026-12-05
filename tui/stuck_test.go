package tui

import (
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
)

// A stuck stop is not a turn cap: say stopped, and do not suggest raising
// max_turns.
func TestRunNotice_Stuck(t *testing.T) {
	got := runNotice(core.TurnResult{Status: "turn_cap", Code: core.ExitTurnCap, Reason: "stuck: 6 denied calls in a row"})
	assert.Eq(t, got, "stopped: stuck: 6 denied calls in a row")
}

func TestHints_StuckSkipsMaxTurnsTip(t *testing.T) {
	m := &Model{o: Options{Hints: true}}
	m.tipRunEnd(core.TurnResult{Status: "turn_cap", Code: core.ExitTurnCap, Reason: "stuck: 6 denied calls in a row"}, false)
	assert.NotContains(t, m.hint, "max_turns")
	m = &Model{o: Options{Hints: true}}
	m.tipRunEnd(core.TurnResult{Status: "turn_cap", Code: core.ExitTurnCap, Reason: "turn cap of 50 reached"}, false)
	assert.Contains(t, m.hint, "max_turns")
}

// Under context_max_tokens the warning colour follows the capped compaction
// point, not the model's 1M window.
func TestStatus_CtxStyleUsesRelief(t *testing.T) {
	s := statusInfo{Model: "glm", Level: core.ShellOnly, Window: 1_048_576, Relief: 256_000, Root: "/x/jas", Prompt: 230_000}
	assert.Contains(t, s.Render(0), ctxHotStyle.Render("21%"))
}

// The context tip measures against the same capped window.
func TestHints_ContextTipUsesRelief(t *testing.T) {
	m := &Model{o: Options{Hints: true}, window: 1_048_576, relief: 256_000}
	m.usage.prompt = 230_000
	m.tipRunEnd(core.TurnResult{Status: "ok"}, false)
	assert.Contains(t, m.hint, "context")
}

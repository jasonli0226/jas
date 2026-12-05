package core_test

import (
	"context"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/providers/fake"
)

// A cap below the window moves the elision trigger to ElideAt*Cap (#333).
func TestBudget_CapTriggersElision(t *testing.T) {
	msgs := toolTurns(32, 4000) // ~160k tokens
	b := &core.Budget{Window: 1_048_576, Cap: 256_000, ElideAt: 0.6, Keep: 1}
	if _, st := b.MaybeElide(msgs); st == nil {
		t.Fatal("expected elision under the cap")
	}
	b = &core.Budget{Window: 1_048_576, ElideAt: 0.6, Keep: 1}
	if _, st := b.MaybeElide(msgs); st != nil {
		t.Fatalf("no cap: stats = %+v", st)
	}
}

// Under a cap, a pass waits for 25% of the cap to accumulate, not 10%.
func TestBudget_CapHysteresis(t *testing.T) {
	b := &core.Budget{Window: 100_000, Cap: 10_000, ElideAt: 0.6, Keep: 6}
	msgs, st := b.MaybeElide(toolTurns(12, 800)) // 12 results of ~1000 tokens
	if st == nil {
		t.Fatal("expected a first pass")
	}
	more := toolTurns(3, 800)[1:]
	grown := append(append([]providers.Message{}, msgs...), more[:4]...) // +~2000 tokens: under 25% of the cap
	if _, st := b.MaybeElide(grown); st != nil {
		t.Fatalf("elided again after %d tokens: %+v", b.Count(grown), st)
	}
	grown = append(grown, more[4:]...) // +~3000: over 25%
	if _, st := b.MaybeElide(grown); st == nil {
		t.Fatal("expected a second pass past the headroom")
	}
}

// A cap above the window changes nothing.
func TestBudget_CapAboveWindowUnchanged(t *testing.T) {
	for _, n := range []int{8, 9, 10, 11} {
		msgs := toolTurns(n, 200) // ~250 tokens per result
		plain := &core.Budget{Window: 4000, ElideAt: 0.6, Keep: 1}
		capped := &core.Budget{Window: 4000, Cap: 256_000, ElideAt: 0.6, Keep: 1}
		_, a := plain.MaybeElide(msgs)
		_, b := capped.MaybeElide(msgs)
		assert.Eq(t, a == nil, b == nil)
	}
}

// The context-full check keeps the model's true window.
func TestBudget_WouldExceedIgnoresCap(t *testing.T) {
	b := &core.Budget{Window: 1_048_576, Cap: 256_000}
	assert.Eq(t, b.WouldExceed([]providers.Message{textMsg(providers.RoleUser, 300_000*4)}), false)
	assert.Eq(t, b.EffWindow(), 256_000)
	assert.Eq(t, (&core.Budget{Window: 8000, Cap: 256_000}).EffWindow(), 8000)
	assert.Eq(t, (&core.Budget{Window: 8000}).EffWindow(), 8000)
}

// On a big window, the cap makes auto-compaction fire at the capped
// threshold (#333).
func TestSession_AutoCompactUnderCap(t *testing.T) {
	r := newRig(t, []fake.Turn{{Text: "A1" + tokens(100)}, {Text: summaryReply}, {Text: "B"}})
	sc := r.sessionConfig()
	sc.Budget = &core.Budget{Window: 1_048_576, Cap: compactWindow, ElideAt: 1, Keep: core.DefaultKeepToolResults}
	sc.Compact = &core.CompactConfig{Reserve: 1500, Keep: 50}
	s, err := core.NewSession(sc)
	assert.NoErr(t, err)
	ctx := context.Background()
	assert.Eq(t, send(t, s, ctx, "u1"+tokens(1200)).Status, "ok")
	assert.Eq(t, send(t, s, ctx, "u2"+tokens(100)).Final, "B")
	assert.Eq(t, len(eventsOf(r.events(t), "compaction")), 1)
}

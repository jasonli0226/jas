package core_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/providers/fake"
)

// checkScript is a RunConfig.Check that answers each round from fails
// (true = failed) and records the rounds it saw.
type checkScript struct {
	fails  []bool
	fix    string
	rounds []int
}

func (c *checkScript) check(_ context.Context, round int) (string, bool) {
	c.rounds = append(c.rounds, round)
	if round > len(c.fails) {
		return "", false
	}
	return c.fix, c.fails[round-1]
}

// lastUserText is the text of the last plain user message in req.
func lastUserText(req providers.Request) string {
	for i := len(req.Messages) - 1; i >= 0; i-- {
		m := req.Messages[i]
		if m.Role != providers.RoleUser {
			continue
		}
		var b strings.Builder
		for _, blk := range m.Content {
			if blk.Type == providers.BlockText {
				b.WriteString(blk.Text)
			}
		}
		if b.Len() > 0 {
			return b.String()
		}
	}
	return ""
}

func TestRun_CheckPass(t *testing.T) {
	r := newRig(t, []fake.Turn{{Text: "done"}})
	c := &checkScript{fails: []bool{false}}
	r.cfg.Check = c.check
	sum, err := core.Run(context.Background(), r.cfg)
	assert.NoErr(t, err)
	assert.Eq(t, sum.Final, "done")
	assert.Eq(t, len(r.prov.Requests), 1)
	assert.Eq(t, len(c.rounds), 1)
}

func TestRun_CheckFixThenPass(t *testing.T) {
	r := newRig(t, []fake.Turn{{Text: "first"}, {Text: "second"}})
	c := &checkScript{fails: []bool{true, false}, fix: "F"}
	r.cfg.Check = c.check
	sum, err := core.Run(context.Background(), r.cfg)
	assert.NoErr(t, err)
	assert.Eq(t, len(r.prov.Requests), 2)
	assert.Eq(t, lastUserText(r.prov.Requests[1]), "F")
	assert.Eq(t, sum.Final, "second")
	assert.Eq(t, len(c.rounds), 2)
	assert.Eq(t, c.rounds[1], 2)
	evs := r.events(t)
	assert.Eq(t, count(evs, "session_started"), 1)
	assert.Eq(t, count(evs, "session_ended"), 1)
	assert.Eq(t, lastEnded(t, evs)["exit_code"].(float64), 0.0)
}

func TestRun_CheckFailsTwice(t *testing.T) {
	r := newRig(t, []fake.Turn{{Text: "first"}, {Text: "second"}})
	c := &checkScript{fails: []bool{true, true}, fix: "F"}
	r.cfg.Check = c.check
	r.cfg.CheckCmd = "make test"
	_, err := core.Run(context.Background(), r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitUnmet)
	assert.Eq(t, err.Error() != "" && strings.Contains(err.Error(), "check failed after the fix round: make test"), true)
	end := lastEnded(t, r.events(t))
	assert.Eq(t, end["exit_code"].(float64), 6.0)
	assert.Eq(t, end["reason"].(string), "check failed after the fix round: make test")
}

func TestRun_FixRoundNoTurnsLeft(t *testing.T) {
	r := newRig(t, []fake.Turn{{Text: "first"}, {Text: "second"}})
	r.cfg.MaxTurns = 1
	c := &checkScript{fails: []bool{true, true}, fix: "F"}
	r.cfg.Check = c.check
	_, err := core.Run(context.Background(), r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitTurnCap)
	assert.Eq(t, len(r.prov.Requests), 1)
	end := lastEnded(t, r.events(t))
	assert.Eq(t, end["status"].(string), "turn_cap")
	assert.Eq(t, end["reason"].(string), "turn cap of 1 reached")
}

func TestRun_FixRoundGetsRemainingTurns(t *testing.T) {
	call := fake.Turn{Calls: []fake.Call{{Name: "ls", Args: `{}`}}}
	r := newRig(t, []fake.Turn{call, {Text: "first"}, call, call, {Text: "never"}})
	r.cfg.MaxTurns = 3
	c := &checkScript{fails: []bool{true, true}, fix: "F"}
	r.cfg.Check = c.check
	_, err := core.Run(context.Background(), r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitTurnCap)
	assert.Eq(t, len(r.prov.Requests), 3)
	assert.Eq(t, lastEnded(t, r.events(t))["reason"].(string), "turn cap of 3 reached")
}

func TestRun_FixRoundBudget(t *testing.T) {
	r := newRig(t, []fake.Turn{
		{Text: "first", Usage: providers.Usage{PromptTokens: 900, CompletionTokens: 50}},
		{Text: "never"},
	})
	r.cfg.MaxOutput = 100
	r.cfg.Tokens = core.NewTokenPool("run", 1000, nil)
	c := &checkScript{fails: []bool{true, true}, fix: "F"}
	r.cfg.Check = c.check
	_, err := core.Run(context.Background(), r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitBudget)
	assert.Eq(t, len(r.prov.Requests), 1)
	assert.Eq(t, len(c.rounds), 1)
}

func TestRun_CheckNotCalledOnFailedTurn(t *testing.T) {
	call := fake.Turn{Calls: []fake.Call{{Name: "ls", Args: `{}`}}}
	r := newRig(t, []fake.Turn{call, call})
	r.cfg.MaxTurns = 1
	c := &checkScript{fails: []bool{true}}
	r.cfg.Check = c.check
	_, err := core.Run(context.Background(), r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitTurnCap)
	assert.Eq(t, len(c.rounds), 0)
}

func TestRun_NilCheckUnchanged(t *testing.T) {
	r := newRig(t, []fake.Turn{{Text: "hello"}})
	_, err := core.Run(context.Background(), r.cfg)
	assert.NoErr(t, err)
	assert.Eq(t, strings.Join(types(r.events(t)), ","), "session_started,user_message,turn_started,usage,assistant_message,turn_ended,session_ended")
}

func TestLogCheckRound(t *testing.T) {
	r := newRig(t, nil)
	assert.NoErr(t, core.LogCheckRound(r.cfg.Log, core.CheckSpec{Cmd: "make", Dir: "/d"}, core.CheckResult{ExitCode: 2, Output: "SECRET"},
		func(s string) string { return strings.ReplaceAll(s, "SECRET", "***") }, 2))
	evs := r.events(t)
	ev := evs[len(evs)-1]
	assert.Eq(t, ev["type"].(string), "check_ran")
	assert.Eq(t, ev["round"].(float64), 2.0)
	assert.Eq(t, ev["exit_code"].(float64), 2.0)
	assert.Eq(t, ev["output"].(string), "***")
}

// cancelCheck fails round 1 after cancelling the run's context, as Ctrl-C
// or --timeout during the check does.
func cancelCheck(cancel context.CancelFunc, c *checkScript) func(context.Context, int) (string, bool) {
	return func(ctx context.Context, round int) (string, bool) {
		cancel()
		return c.check(ctx, round)
	}
}

func TestRun_CheckCancelledNoTurnsLeft(t *testing.T) {
	r := newRig(t, []fake.Turn{{Text: "first"}, {Text: "never"}})
	r.cfg.MaxTurns = 1
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &checkScript{fails: []bool{true}, fix: "F"}
	r.cfg.Check = cancelCheck(cancel, c)
	_, err := core.Run(ctx, r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitInterrupted)
	end := lastEnded(t, r.events(t))
	assert.Eq(t, end["status"].(string), "interrupted")
}

func TestRun_CheckCancelledTurnsLeft(t *testing.T) {
	r := newRig(t, []fake.Turn{{Text: "first"}, {Text: "never"}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &checkScript{fails: []bool{true}, fix: "F"}
	r.cfg.Check = cancelCheck(cancel, c)
	_, err := core.Run(ctx, r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitInterrupted)
	evs := r.events(t)
	assert.Eq(t, count(evs, "user_message"), 1) // the fix text is not sent
	assert.Eq(t, len(r.prov.Requests), 1)
	assert.Eq(t, lastEnded(t, evs)["status"].(string), "interrupted")
}

// --timeout expiring during the round-1 check is a budget stop (exit 7).
func TestRun_CheckTimedOut(t *testing.T) {
	r := newRig(t, []fake.Turn{{Text: "first"}, {Text: "never"}})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	c := &checkScript{fails: []bool{true}, fix: "F"}
	r.cfg.Check = func(ctx context.Context, round int) (string, bool) {
		<-ctx.Done()
		return c.check(ctx, round)
	}
	_, err := core.Run(ctx, r.cfg)
	assert.Eq(t, exitCode(t, err), core.ExitBudget)
	assert.Eq(t, len(r.prov.Requests), 1)
	evs := r.events(t)
	assert.Eq(t, count(evs, "user_message"), 1) // the fix text is not sent
	assert.Eq(t, lastEnded(t, evs)["reason"].(string), "timeout")
}

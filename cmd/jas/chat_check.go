package main

import (
	"context"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/scenario"
	"github.com/jasonli0226/jas-agent/tools"
	"github.com/jasonli0226/jas-agent/tui"
)

// checkLogRef is the live session's log, where /check logs check_ran.
type checkLogRef struct{ log core.EventLog }

// trackWrites composes the chat's write tracking onto x's Touched hook: a
// write or edit that succeeded flips the flag TakeTouched reads. Changed
// files in the chat are only the agent's: the owner edits files meanwhile,
// so there is no git snapshot. A new session starts unflagged.
func (b *chatBackend) trackWrites(x *core.Executor) {
	b.wrote.Store(false)
	prev := x.Touched
	x.Touched = func(tool, path string) {
		if path != "" && (tool == "write" || tool == "edit") {
			b.wrote.Store(true)
		}
		if prev != nil {
			prev(tool, path)
		}
	}
}

// TakeTouched reports whether a write or edit succeeded since the last
// call, and resets it.
func (b *chatBackend) TakeTouched() bool { return b.wrote.Swap(false) }

// CheckMode is the scenario_check setting: off or turn.
func (b *chatBackend) CheckMode() string {
	if b.e.cfg.ScenarioCheck == "" {
		return "off"
	}
	return b.e.cfg.ScenarioCheck
}

// TaskDelivery is the auto_continue_tasks setting: ask, auto or never.
func (b *chatBackend) TaskDelivery() string {
	if b.e.cfg.AutoContinue == "" {
		return "ask"
	}
	return b.e.cfg.AutoContinue
}

// RunCheck runs the scenario's check in the project root with the shell's
// environment and logs check_ran (round 1) to the live session. The chat
// calls it from a command, never from Update.
func (b *chatBackend) RunCheck(ctx context.Context) (tui.CheckOutcome, bool) {
	e := b.e
	cmd := scenarioCheck(e)
	if cmd == "" {
		return tui.CheckOutcome{}, false
	}
	spec := core.CheckSpec{Cmd: cmd, Dir: e.root, Env: tools.ShellEnv(e.policy.Env), Timeout: scenario.DefaultTimeout}
	r := core.RunCheck(ctx, spec, tools.RunShell)
	out := tui.CheckOutcome{
		Cmd: cmd, ExitCode: r.ExitCode, TimedOut: r.TimedOut, Duration: r.Duration, Tail: e.red.Redact(r.Output),
	}
	if ref := b.checkLog.Load(); ref != nil {
		out.LogErr = core.LogCheckRound(ref.log, spec, r, e.red.Redact, 1)
	}
	return out, true
}

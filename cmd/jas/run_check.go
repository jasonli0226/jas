package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"sync/atomic"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/scenario"
	"github.com/jasonli0226/jas-agent/tools"
)

// gitStatusTimeout bounds each git status snapshot.
const gitStatusTimeout = 30 * time.Second

// scenarioCheck is the scenario's check command, "" without one.
func scenarioCheck(e *env) string {
	if e.scenario == nil {
		return ""
	}
	return e.scenario.Check
}

// trackChanges reports whether the run changed anything: a write or edit
// succeeded (x's Touched hook, composed with any hook already set; a shell
// call does not count), or, in a git repo, git status --porcelain differs
// from its snapshot taken now. Outside git, or when a snapshot fails, only
// write/edit count.
func trackChanges(x *core.Executor, root string) func() bool {
	var wrote atomic.Bool
	prev := x.Touched
	x.Touched = func(tool, path string) {
		if path != "" && (tool == "write" || tool == "edit") {
			wrote.Store(true)
		}
		if prev != nil {
			prev(tool, path)
		}
	}
	before, inGit := gitStatusSnapshot(root)
	return func() bool {
		if wrote.Load() {
			return true
		}
		if !inGit {
			return false
		}
		after, ok := gitStatusSnapshot(root)
		return ok && after != before
	}
}

// gitStatusSnapshot is root's git status --porcelain (untracked files
// included); ok is false outside git or when git fails.
func gitStatusSnapshot(root string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), gitStatusTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", root, "status", "--porcelain", "--untracked-files=all").Output()
	if err != nil {
		return "", false
	}
	return string(out), true
}

// runCheckHook is jas run's RunConfig.Check: round 1 runs the scenario's
// check only when changed reports a change; each run is logged as
// check_ran with its round. A failure returns the fix-round message; a
// round-1 failure also says so on stderr (both modes: --json readers take
// stdout only).
func runCheckHook(e *env, log core.EventLog, changed func() bool) func(ctx context.Context, round int) (string, bool) {
	spec := core.CheckSpec{
		Cmd: e.scenario.Check, Dir: e.root, Env: tools.ShellEnv(e.policy.Env), Timeout: scenario.DefaultTimeout,
	}
	return func(ctx context.Context, round int) (string, bool) {
		if round == 1 && !changed() {
			return "", false
		}
		r := core.RunCheck(ctx, spec, tools.RunShell)
		if err := core.LogCheckRound(log, spec, r, e.red.Redact, round); err != nil {
			fmt.Fprintln(os.Stderr, core.Sanitize(e.red.Redact("jas: check_ran: "+err.Error())))
		}
		if r.ExitCode == 0 {
			return "", false
		}
		if round == 1 && ctx.Err() == nil {
			fmt.Fprintln(os.Stderr, checkFailedNotice(spec.Cmd, r, e.red.Redact))
		}
		return core.CheckFixMessage(spec.Cmd, r, e.red.Redact), true
	}
}

// checkFailedNotice is the stderr line for a round-1 check failure,
// redacted and safe for a terminal.
func checkFailedNotice(cmd string, r core.CheckResult, redact func(string) string) string {
	status := fmt.Sprintf("exit %d", r.ExitCode)
	switch {
	case r.TimedOut:
		status = "timed out"
	case r.ExitCode < 0:
		status = "could not run"
	}
	return core.SanitizeLine(redact(fmt.Sprintf("jas: check failed: %s (%s); one fix round", cmd, status)))
}

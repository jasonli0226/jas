package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
)

const (
	checkMissing    = "no check: add check: to .jas/scenario.yaml"
	checkSendPrompt = "send the output to the model? [y/N]"
	checkRunning    = "a check is running · wait for it"
	checkLiveLine   = "running the project check…"
	checkModeTurn   = "turn" // scenario_check: check after a turn that changed files
	checkTool       = "check"
)

// checkRun is the scenario check while it runs.
type checkRun struct {
	cancel context.CancelFunc
}

// checkDoneMsg reports a finished scenario check. ok is false when the
// project has no check; auto marks a turn-end check whose failure goes to
// the model at once.
type checkDoneMsg struct {
	out  CheckOutcome
	ok   bool
	auto bool
}

// cmdCheck is /check: run the scenario check now.
func (m *Model) cmdCheck(string) tea.Cmd {
	if m.checking != nil {
		return m.notice(checkRunning)
	}
	return m.startCheck(false)
}

// startCheck runs the check in a command, off the event loop: the backend
// logs check_ran to the session log (AGENTS.md: never from Update).
func (m *Model) startCheck(auto bool) tea.Cmd {
	ctx, cancel := context.WithCancel(context.Background())
	m.checking = &checkRun{cancel: cancel}
	b := m.b
	return func() tea.Msg {
		defer cancel()
		out, ok := b.RunCheck(ctx)
		return checkDoneMsg{out: out, ok: ok, auto: auto}
	}
}

// turnCheck starts the check after a turn that ended ok and changed files,
// when scenario_check is turn. fix marks the turn that answered an
// auto-sent failure: its own failure is offered, never sent (no loop).
func (m *Model) turnCheck(res core.TurnResult, err error, fix bool) tea.Cmd {
	if err != nil || res.Status != "ok" || m.quitting || m.reloading || m.checking != nil {
		return nil
	}
	touched := m.b.TakeTouched() // read every turn, so a later switch to turn starts clean
	if !touched || m.b.CheckMode() != checkModeTurn {
		return nil
	}
	return m.startCheck(!fix)
}

// onCheckDone prints the verdict. A failure from a turn-end check is sent
// to the model as the next message when the chat is free; otherwise the
// owner is asked whether to send it.
func (m *Model) onCheckDone(msg checkDoneMsg) tea.Cmd {
	m.checking = nil
	var logErr tea.Cmd
	if err := msg.out.LogErr; err != nil {
		logErr = m.print(errStyle.Render("event log error: " + m.clean(err.Error())))
	}
	return tea.Batch(logErr, m.checkVerdict(msg))
}

// checkVerdict prints the outcome and acts on a failure.
func (m *Model) checkVerdict(msg checkDoneMsg) tea.Cmd {
	if !msg.ok {
		if msg.auto {
			return nil // scenario_check is turn, but the project has no check
		}
		return m.notice(checkMissing)
	}
	o := msg.out
	if o.ExitCode == 0 && !o.TimedOut {
		return m.notice(fmt.Sprintf("check passed: %s (%s)", o.Cmd, formatElapsed(o.Duration)))
	}
	m.lastTool = ToolOutput{Tool: checkTool, Subject: m.clean(o.Cmd), Status: "error", Output: o.Tail}
	verdict := m.print(m.tr.Notice(errStyle.Render(m.clean(failVerdict(o))))...)
	if msg.auto && m.canSendCheck() {
		return tea.Batch(verdict, m.sendCheck(o, true))
	}
	return tea.Batch(verdict, m.onFarmAsk(farmAskMsg{
		prompt: checkSendPrompt,
		quiet:  true,
		then: func(ans string) tea.Cmd {
			if !isYes(ans) || !m.canSendCheck() {
				return nil
			}
			return m.sendCheck(o, false)
		},
	}))
}

// failVerdict is the one-line failure verdict.
func failVerdict(o CheckOutcome) string {
	status := fmt.Sprintf("exit %d", o.ExitCode)
	if o.TimedOut {
		status = "timed out"
	}
	return fmt.Sprintf("check failed: %s (%s)", o.Cmd, status)
}

// canSendCheck reports whether a check failure may start a turn now.
func (m *Model) canSendCheck() bool {
	return m.live != nil && !m.running() && !m.quitting && !m.reloading && m.ask == nil && m.approval == nil
}

// sendCheck sends the failure to the model, worded as jas run's fix round.
// The transcript shows the request line; the output tail goes along.
// auto marks the turn as the answer to an auto-sent failure.
func (m *Model) sendCheck(o CheckOutcome, auto bool) tea.Cmd {
	text := core.CheckFixMessage(o.Cmd, core.CheckResult{ExitCode: o.ExitCode, TimedOut: o.TimedOut, Output: o.Tail}, nil)
	head, _, _ := strings.Cut(text, "\n")
	shown := append(m.tr.User(head), m.tr.Notice(dimStyle.Render("(check output attached)"))...)
	if note, label := m.takeNotes(); note != "" {
		shown = append(shown, m.tr.Notice(dimStyle.Render("("+label+" attached)"))...)
		text = note + "\n\n" + text
	}
	m.fixTurn = auto
	return m.startRun(text, shown)
}

// isYes reads a y/N answer; anything but y or yes is no.
func isYes(ans string) bool {
	a := strings.ToLower(strings.TrimSpace(ans))
	return a == "y" || a == "yes"
}

// checkLine is the live-region line while a check runs.
func (m *Model) checkLine() string {
	if m.checking == nil {
		return ""
	}
	return dimStyle.Render(checkLiveLine)
}

// cancelCheck stops a running check (on quit and shutdown).
func (m *Model) cancelCheck() {
	if m.checking != nil {
		m.checking.cancel()
	}
}

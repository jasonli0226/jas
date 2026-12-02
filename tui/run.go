package tui

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
)

// followSep joins follow-ups queued during one run into the next message.
const followSep = "\n\n"

// runDoneMsg reports that a Send returned.
type runDoneMsg struct {
	gen int
	res core.TurnResult
	err error
}

// compactDoneMsg reports that a /compact returned.
type compactDoneMsg struct {
	gen int
	res core.CompactResult
	err error
}

// reloadDoneMsg reports that a /reload returned.
type reloadDoneMsg struct {
	notices []string
	err     error
}

// newContextMsg reports that /new's rescan of skills and context returned;
// the fresh session opens on it.
type newContextMsg struct {
	notices []string
	err     error
}

// profileDoneMsg reports that a /profile switch returned.
type profileDoneMsg struct {
	sw        ProfileSwitch
	err       error
	defaulted bool // the default profile was stored before the switch
}

// activeRun is a Send or a /compact in progress on its own goroutine.
type activeRun struct {
	cancel  context.CancelFunc
	done    chan struct{} // closed when the work returns
	compact bool          // a /compact, which prints its own result line
	started time.Time     // when spawn began; drives the loader elapsed
}

func (m *Model) running() bool { return m.run != nil }

// spawn makes work the active run: it runs on a goroutine with a cancellable
// ctx and posts the message it returns.
func (m *Model) spawn(compact bool, work func(context.Context) tea.Msg) {
	ctx, cancel := context.WithCancel(context.Background())
	r := &activeRun{cancel: cancel, done: make(chan struct{}), compact: compact, started: m.o.Now()}
	m.run = r
	m.frame = 0 // the loader starts from the first frame
	send := m.send
	go func() {
		msg := work(ctx)
		close(r.done)
		send(msg)
	}()
}

// startRun prints the shown blocks and sends text on a goroutine, which
// posts runDoneMsg when Send returns. Background task results still held go
// first in the message; Deliver logs, so it runs on the goroutine. The run
// also resolves every armed delivery offer: the held results ride the
// message, so the offers must not open after it naming ids already sent.
func (m *Model) startRun(text string, shown []string) tea.Cmd {
	m.resolveDelivery()
	gen, s, tk := m.gen, m.live.Session, m.live.Tasks
	m.spawn(false, func(ctx context.Context) tea.Msg {
		if tk != nil {
			if note, _ := tk.Deliver("message"); note != "" {
				text = note + "\n\n" + text
			}
		}
		res, err := s.Send(ctx, text)
		return runDoneMsg{gen: gen, res: res, err: err}
	})
	return tea.Batch(m.print(shown...), m.armTick())
}

// startCompact compacts the session on a goroutine, which posts
// compactDoneMsg when Compact returns.
func (m *Model) startCompact(focus string) tea.Cmd {
	gen, s := m.gen, m.live.Session
	m.spawn(true, func(ctx context.Context) tea.Msg {
		res, err := s.Compact(ctx, focus)
		return compactDoneMsg{gen: gen, res: res, err: err}
	})
	return tea.Batch(m.notice("compacting…"), m.armTick())
}

// onEvent tracks usage, steering delivery and compaction, and prints tool
// and compaction rows.
func (m *Model) onEvent(msg eventMsg) tea.Cmd {
	switch msg.typ {
	case core.EvUsage:
		m.usage.prompt = intField(msg.data, "prompt_tokens")
		m.usage.in += m.usage.prompt
		m.usage.out += intField(msg.data, "completion_tokens")
	case core.EvTaskFinished:
		// A background researcher's own model calls: count them live. Replay
		// prints through the transcript only, so a resume never adds them.
		m.usage.in += intField(msg.data, "in_tokens")
		m.usage.out += intField(msg.data, "out_tokens")
		// A task that finished while the chat is idle offers or starts its
		// delivery per auto_continue_tasks. Replay prints history directly
		// (History, not Event), so this only sees live finishes.
		if !m.running() {
			blocks := m.tr.Event(msg.typ, msg.data, m.o.Now())
			return tea.Batch(m.print(blocks...), m.armDeliveryHeld())
		}
	case core.EvUserMessage:
		if steer, _ := msg.data["steer"].(bool); steer {
			m.queued = nil // the loop delivered every queued text at once
			// Print the delivered steering as a user block so the reply that
			// follows opens a new agent turn instead of continuing the last.
			blocks := m.tr.Flush(m.o.Now())
			return m.print(append(blocks, m.tr.User(contentText(msg.data))...)...)
		}
	case core.EvCompaction:
		// The next request sends only what is left, so ctx% drops now.
		m.usage.prompt = intField(msg.data, "tokens_after")
		if u, ok := msg.data["usage"].(map[string]any); ok {
			m.usage.in += intField(u, "prompt_tokens")
			m.usage.out += intField(u, "completion_tokens")
		}
		if m.run != nil && m.run.compact {
			return nil // /compact prints its own line when it returns
		}
	}
	blocks := m.tr.Event(msg.typ, msg.data, m.o.Now())
	if msg.typ == core.EvToolResult {
		m.noteLastTool()
		status, _ := msg.data["status"].(string)
		m.tipToolResult(status)
	}
	return m.print(blocks...)
}

// contentText joins the text blocks of a user_message payload as the
// redacting UI delivers it (decoded JSON).
func contentText(data map[string]any) string {
	blocks, _ := data["content"].([]any)
	var parts []string
	for _, b := range blocks {
		if blk, ok := b.(map[string]any); ok && blk["type"] == "text" {
			if s, _ := blk["text"].(string); s != "" {
				parts = append(parts, s)
			}
		}
	}
	return strings.Join(parts, "\n")
}

// intField reads a number from an event payload: ints straight from core,
// json.Number after the redacting UI (it decodes with UseNumber), float64
// after a plain JSON round trip.
func intField(data map[string]any, key string) int {
	switch v := data[key].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return int(n)
		}
		f, _ := v.Float64()
		return int(f)
	}
	return 0
}

// onRunDone ends a run: steering that never reached the model goes back in
// front of the input, the partial block and any notice are printed, and a
// pending quit proceeds.
func (m *Model) onRunDone(msg runDoneMsg) tea.Cmd {
	m.run.cancel()
	m.run = nil
	touched := m.b.TakeTouched() // drained at every turn end, so no path leaks it into the next turn
	fix := m.fixTurn
	m.fixTurn = false
	m.queued = nil
	if m.approval != nil && m.approval.task == 0 {
		m.approval = nil // the run's ctx is done, so its gate stopped waiting
		m.restoreInput()
	}
	if msg.res.Final != "" {
		m.reply = msg.res.Final
	}
	var follow string
	if msg.res.Status == "ok" && msg.err == nil && !m.quitting && len(m.askPending) == 0 {
		follow, m.followUps = strings.Join(m.followUps, followSep), nil
	}
	restored := m.restoreQueued()
	m.tipRunEnd(msg.res.Code, restored)
	m.branch = gitBranch(m.o.Root) // the run may have switched branches
	blocks := m.tr.Flush(m.o.Now())
	if n := runNotice(msg.res); n != "" {
		blocks = append(blocks, m.tr.Notice(dimStyle.Render(m.o.Redact(n)))...)
	}
	if msg.err != nil {
		blocks = append(blocks, m.tr.Notice(errStyle.Render("event log error: "+m.clean(msg.err.Error())))...)
	}
	var closeCmd tea.Cmd
	if m.quitting {
		closeCmd = m.closeSession() // before print, so flush waits for the close
	}
	printCmd := m.print(blocks...)
	if follow != "" { // printed after the run's blocks: the outbox keeps order
		shown := m.tr.User(follow)
		if note, label := m.takeNotes(); note != "" {
			shown = append(shown, m.tr.Notice(dimStyle.Render("("+label+" attached)"))...)
			follow = note + "\n\n" + follow
		}
		return tea.Batch(printCmd, m.startRun(follow, shown))
	}
	return tea.Batch(closeCmd, printCmd, m.openPrompts(), m.turnCheck(msg.res, msg.err, fix, touched), m.armDeliveryHeld())
}

// restoreQueued puts steering that never reached the model, then follow-ups
// not sent, back in front of the input. It reports whether any came back.
func (m *Model) restoreQueued() bool {
	left := append(m.live.Session.TakeSteering(), m.followUps...)
	m.followUps = nil
	if len(left) == 0 {
		return false
	}
	text := strings.Join(left, "\n")
	if cur := m.input.Value(); cur != "" {
		text += "\n" + cur
	}
	m.input.SetValue(text)
	return true
}

// onCompactDone ends a /compact: it prints the outcome, puts back steering
// typed meanwhile and lets a pending quit proceed.
func (m *Model) onCompactDone(msg compactDoneMsg) tea.Cmd {
	m.run.cancel()
	m.run = nil
	m.queued = nil
	m.restoreQueued()
	var line string
	switch {
	case msg.err == nil:
		m.usage.prompt = msg.res.TokensAfter
		line = dimStyle.Render(fmt.Sprintf("compacted %d messages · %s → %s tok",
			msg.res.Messages, formatTokens(msg.res.TokensBefore), formatTokens(msg.res.TokensAfter)))
	case errors.Is(msg.err, core.ErrNothingToCompact):
		line = dimStyle.Render("nothing to compact yet")
	case errors.Is(msg.err, context.Canceled): // Esc or quit
		line = dimStyle.Render("interrupted")
	default:
		reason := strings.TrimPrefix(msg.err.Error(), compactFailed)
		line = errStyle.Render(compactFailed + m.clean(reason))
	}
	var closeCmd tea.Cmd
	if m.quitting {
		closeCmd = m.closeSession() // before print, so flush waits for the close
	}
	return tea.Batch(closeCmd, m.print(m.tr.Notice(line)...), m.openPrompts(), m.armDeliveryHeld())
}

// onApproval takes an approval prompt. A main-session prompt that arrives
// with no run to answer for is refused at once; otherwise it opens now, or,
// while a researcher's prompt is open, waits at the front of the queue. A
// researcher's prompt waits in turn for the chat to be idle (openParked).
func (m *Model) onApproval(msg approvalMsg) tea.Cmd {
	if msg.task != 0 {
		m.approvalPending = append(m.approvalPending, msg)
		return m.openParked()
	}
	if m.run == nil {
		msg.reply <- ""
		return nil
	}
	if m.approval != nil { // a researcher's prompt: the main one goes next
		m.approvalPending = append([]approvalMsg{msg}, m.approvalPending...)
		return nil
	}
	return m.openApproval(msg)
}

// openApproval opens the approval prompt, closing any open picker so Enter
// answers the prompt. A diff prints first, after the model's pending text
// and under a "<tool> <path>" header, in the tool group.
func (m *Model) openApproval(msg approvalMsg) tea.Cmd {
	var cmd tea.Cmd
	if msg.diff != nil {
		out := append(m.tr.Settle(m.o.Now()), m.tr.ToolGroup()...)
		out = append(out, cutRow(msg.header, m.width))
		cmd = m.print(append(out, renderDiff(msg.diff, m.width, 0)...)...)
	}
	m.approval = &msg
	m.stashInput()
	m.tip(hintApproval, "y allows once · a or always allows matching calls until jas quits · other text denies and steers")
	return cmd
}

// openParked opens the next queued approval prompt when it can: a main one
// at the front once no prompt is open (refused if its run has ended), a
// researcher's only when no main turn runs, no prompt is open, no question
// is pending, the input box is empty and the owner has not pressed a key for
// researcherPromptIdle. When only the draft or typing holds it back, a timer
// re-checks later. Nothing opens once the chat is quitting.
func (m *Model) openParked() tea.Cmd {
	if m.quitting {
		return nil
	}
	for m.approval == nil && m.ask == nil && len(m.approvalPending) > 0 {
		next := m.approvalPending[0]
		if next.task != 0 && (m.running() || len(m.askPending) > 0) {
			return nil
		}
		if next.task != 0 {
			if wait := m.typingWait(); wait > 0 {
				return m.armParkedTick(wait)
			}
		}
		m.approvalPending = m.approvalPending[1:]
		if next.task == 0 && m.run == nil {
			next.reply <- "" // its run is over; the gate stopped waiting
			continue
		}
		return m.openApproval(next)
	}
	return nil
}

// typingWait is how long a researcher's prompt should still wait for the
// owner: researcherPromptIdle while a draft is in the input box, else what is
// left of researcherPromptIdle since the last key press (<= 0: none).
func (m *Model) typingWait() time.Duration {
	if m.input.Value() != "" {
		return researcherPromptIdle
	}
	if m.lastKey.IsZero() {
		return 0
	}
	return researcherPromptIdle - m.o.Now().Sub(m.lastKey)
}

// armParkedTick arms one re-check of the parked prompts after d; while one
// is armed it does nothing.
func (m *Model) armParkedTick(d time.Duration) tea.Cmd {
	if m.parkTickPend {
		return nil
	}
	m.parkTickPend = true
	return m.after(d, func(time.Time) tea.Msg { return parkedTickMsg{} })
}

// onParkedTick re-checks the parked prompts (researcher approvals and
// delivery offers).
func (m *Model) onParkedTick() tea.Cmd {
	m.parkTickPend = false
	if m.approval == nil && m.ask == nil && m.deliver == nil {
		if cmd := m.openParkedDelivery(); cmd != nil {
			return tea.Batch(cmd, m.openParked())
		}
	}
	return m.openParked()
}

// onApprovalGone withdraws a researcher's prompt whose call ended: dropped
// from the queue, or closed with the input given back.
func (m *Model) onApprovalGone(msg approvalGoneMsg) tea.Cmd {
	if m.approval != nil && m.approval.reply == msg.reply {
		m.approval = nil
		return m.approvalDone()
	}
	m.approvalPending = slices.DeleteFunc(m.approvalPending, func(a approvalMsg) bool { return a.reply == msg.reply })
	return nil
}

// denyApprovals refuses the open and every queued approval prompt (on quit).
func (m *Model) denyApprovals() {
	if m.approval != nil {
		m.approval.reply <- "" // buffered; a gate already gone never reads it
		m.approval = nil
	}
	for _, a := range m.approvalPending {
		a.reply <- ""
	}
	m.approvalPending = nil
}

// answerApproval sends the input to the open prompt and closes it. Free text
// is a denial that is also queued as steering, before the reply, so the loop
// has it when the denied result goes back to the model.
func (m *Model) answerApproval() tea.Cmd {
	text := m.submitText()
	m.input.Reset()
	if strings.HasPrefix(text, "/") { // a command is not an answer: ask again
		if m.approval.task != 0 {
			// A researcher's prompt can be dismissed by stopping a task: its
			// gate withdraws the prompt (approvalGoneMsg).
			if id, ok := tasksStopArg(text); ok {
				return m.stopTask(id)
			}
			m.hint = "answer the approval first (y, N, a or always) or /tasks stop <n>; commands work after"
			return nil
		}
		m.hint = "answer the approval first (y, N, a or always); commands work after"
		return nil
	}
	a := m.approval
	var steerCmd tea.Cmd
	if replySteers(text) {
		steerCmd = m.steerOwner(a.task, text)
	}
	a.reply <- text // buffered: the gate waits for exactly one answer
	m.approval = nil
	return tea.Batch(steerCmd, m.approvalDone())
}

// tasksStopArg is n from "/tasks stop <n>", the one command a researcher's
// open prompt takes.
func tasksStopArg(text string) (string, bool) {
	f := strings.Fields(text)
	if len(f) != 3 || f[0] != "/tasks" || f[1] != "stop" {
		return "", false
	}
	return f[2], true
}

// steerOwner sends free text from an approval answer to the prompt's owner:
// the main session (queued before the reply, so the loop has it when the
// denied result goes back to the model) or researcher task.
func (m *Model) steerOwner(task int, text string) tea.Cmd {
	if task == 0 {
		m.live.Session.Steer(text)
		m.queued = append(m.queued, text)
		return nil
	}
	if m.live.Tasks == nil {
		return m.notice(fmt.Sprintf("research#%d is gone; not steered", task))
	}
	if err := m.live.Tasks.Steer(task, text); err != nil {
		return m.notice(fmt.Sprintf("research#%d not steered: %v", task, err))
	}
	return nil
}

// runNotice is the line printed after a run that did not end ok.
func runNotice(res core.TurnResult) string {
	reason := core.Sanitize(res.Reason)
	switch res.Status {
	case "ok":
		return ""
	case "interrupted":
		return "interrupted"
	case "turn_cap":
		return "turn cap reached: " + reason
	case "output_cap":
		return reason + "; raise it with /settings max_output_tokens"
	case "context_full":
		return "context window full: start a /new chat"
	case "failed":
		return "failed: " + reason
	}
	return core.Sanitize(res.Status) + ": " + reason
}

// quit cancels an active run and waits for it (onRunDone or onCompactDone
// resumes the quit), then closes the session; the program ends after the
// last print.
func (m *Model) quit() tea.Cmd {
	m.cancelAsks()
	m.denyApprovals()
	m.resolveDelivery() // held results stay held for the next session
	m.cancelCheck()
	m.quitting = true
	if m.bang != nil {
		m.bang.cancel() // the owner's ! command dies with the chat
	}
	if m.run != nil {
		m.run.cancel()
		return nil
	}
	if m.opening != nil {
		return nil // onSession closes the session once it arrives
	}
	if cmd := m.closeSession(); cmd != nil {
		return cmd
	}
	return m.flush()
}

// sessionCloser closes one session exactly once; a concurrent caller waits
// for the first close to finish and gets its error.
type sessionCloser struct {
	live *Live
	once sync.Once
	err  error
}

func (c *sessionCloser) close(status string, code int) error {
	c.once.Do(func() { c.err = c.live.Close(status, code) })
	return c.err
}

// closeSession closes the live session from a command, off the event loop.
func (m *Model) closeSession() tea.Cmd {
	if m.closer == nil || m.closing || m.closed {
		return nil
	}
	m.closing = true
	c := m.closer
	return func() tea.Msg { return closedMsg{err: c.close("ok", core.ExitOK)} }
}

func (m *Model) onClosed(msg closedMsg) tea.Cmd {
	m.closing, m.closed = false, true
	if msg.err != nil {
		return m.print(errStyle.Render("event log error: " + m.clean(msg.err.Error())))
	}
	return m.print("session " + m.clean(m.live.ID) + " saved · jas --continue to resume")
}

// shutdown runs after the program has exited. It stops a run, waits for a
// session still opening or closing, and closes any session left open (the
// program ended without a clean quit, e.g. ctx cancelled).
func (m *Model) shutdown() error {
	if m.bang != nil {
		m.bang.cancel()
	}
	m.cancelCheck()
	if m.run != nil {
		m.run.cancel()
		<-m.run.done
	}
	// A pending open that never ran leaves the current session to close
	// below. One that ran lost its sessionMsg; its command closed the session
	// it replaced, so the new one is left to close.
	if p := m.opening; p != nil && !p.claimed.CompareAndSwap(false, true) {
		<-p.done
		if p.live != nil {
			m.closer, m.closed = &sessionCloser{live: p.live}, false
		}
	}
	if m.closer == nil || m.closed {
		return nil
	}
	return m.closer.close("interrupted", core.ExitInterrupted)
}

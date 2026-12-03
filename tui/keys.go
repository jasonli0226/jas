package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

const (
	quitWindow = time.Second // two Ctrl-C presses closer than this quit
	quitHint   = "press Ctrl-C again to quit"
)

// physicalShift reports whether a Shift key is currently held on the host
// console. On native Windows it polls GetAsyncKeyState (same approach as
// pi); elsewhere it is always false. Tests may override it.
var physicalShift = shiftHeld

// onKey handles a key press: Enter, Esc, Ctrl-L, Ctrl-O and Ctrl-C are the
// chat's own; the rest edit the input.
func (m *Model) onKey(msg tea.KeyPressMsg) tea.Cmd {
	if m.quitting {
		return nil
	}
	m.lastKey = m.o.Now() // a researcher's prompt waits for a pause
	k := msg.String()
	// Native Windows terminals often collapse Shift+Enter to plain Enter
	// (or ESC+Enter). Poll the physical Shift key like pi and rewrite so
	// the textarea InsertNewline binding fires.
	if physicalShift() {
		switch k {
		case "enter", "alt+enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}
			k = "shift+enter"
		}
	}
	// Ctrl+L clears the view and reprints the banner; keep the session.
	// Handled before the picker so it works while a picker is open (pickers
	// do not use Ctrl+L).
	if k == "ctrl+l" {
		m.hint = ""
		return m.clearView()
	}
	if k == "ctrl+o" {
		m.hint = ""
		m.toggleToolExpand()
		return nil
	}
	if m.picker != nil && m.approval == nil { // an approval prompt comes first
		return m.onPickerKey(msg)
	}
	if k != "ctrl+c" {
		m.hint = ""
	}
	if menu := m.slashMenu(); menu != nil && m.onSlashKey(menu, msg) {
		return nil
	}
	switch k {
	case "enter":
		return m.onEnter()
	case "esc":
		if m.toolExpand {
			m.toolExpand = false
			m.toolExpandOff = 0
			return nil
		}
		var next tea.Cmd
		if m.deliver != nil {
			m.dismissDelivery()
			// Esc, like n, re-arms so the held results are re-offered on the
			// next idle moment instead of waiting for the next finish.
			next = tea.Batch(m.openPrompts(), m.armDeliveryHeld())
		}
		if m.approval != nil {
			if m.approval.task != 0 {
				m.approval.reply <- "" // Esc denies a researcher's call; its task runs on
				m.approval = nil
				next = m.approvalDone() // no run may end to open what waits
			} else {
				m.approval = nil // the cancelled ctx unblocks the gate
				m.restoreInput()
			}
		}
		if m.run != nil {
			m.run.cancel()
		}
		return next
	case "ctrl+c":
		return m.onCtrlC()
	case "ctrl+q":
		return m.onFollowUp()
	case "alt+up":
		if m.popQueued() {
			return nil
		}
	case "up", "down":
		if m.toolExpand && m.scrollToolExpand(k) {
			return nil
		}
		if m.onHistoryKey(k) {
			return nil
		}
	}
	if m.deletePasteMarker(k) {
		return nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return cmd
}

// onEnter routes submitted input: the answer to an open approval prompt, a
// slash command, steering while a run is active, or a new run. Nothing is
// submitted while a session is opening.
func (m *Model) onEnter() tea.Cmd {
	if m.approval != nil {
		return m.answerApproval()
	}
	if m.ask != nil {
		return m.answerAsk()
	}
	if m.deliver != nil {
		return m.answerDelivery()
	}
	raw, text := strings.TrimSpace(m.input.Value()), m.submitText()
	if text == "" || m.live == nil || m.opening != nil {
		return nil
	}
	if m.reloading && !strings.HasPrefix(text, "/") {
		return m.notice(waitNotice) // a reload or profile switch owns the session
	}
	m.hist.add(raw) // keeps paste markers; Up brings back the short form
	if strings.HasPrefix(text, "/") {
		return m.command(text)
	}
	if isBang(text) {
		return m.runBang(text)
	}
	m.input.Reset()
	m.tipURL(text)
	if m.running() {
		m.live.Session.Steer(text)
		m.queued = append(m.queued, text)
		m.tip(hintSteer, "that steers the reply now · Ctrl+Q queues a message for after the run")
		return nil
	}
	if note, label := m.takeNotes(); note != "" {
		shown := append(m.tr.User(text), m.tr.Notice(dimStyle.Render("("+label+" attached)"))...)
		return m.startRun(note+"\n\n"+text, shown)
	}
	return m.startRun(text, m.tr.User(text))
}

// onFollowUp queues the input as a follow-up while a run is active: unlike a
// steer it never enters the running loop, and goes out as the next message
// once the run ends ok. Anywhere else (idle, a prompt or command) it acts
// like Enter.
func (m *Model) onFollowUp() tea.Cmd {
	raw, text := strings.TrimSpace(m.input.Value()), m.submitText()
	if !m.running() || m.approval != nil || m.ask != nil ||
		text == "" || strings.HasPrefix(text, "/") || isBang(text) {
		return m.onEnter()
	}
	m.hist.add(raw)
	m.input.Reset()
	m.followUps = append(m.followUps, text)
	return nil
}

// popQueued moves every queued steer and follow-up back into the input, in
// front of the draft, so the owner can edit or drop them. false when there
// was nothing to pop.
func (m *Model) popQueued() bool {
	if m.live == nil || (len(m.queued) == 0 && len(m.followUps) == 0) {
		return false
	}
	m.queued = nil
	m.restoreQueued()
	return true
}

// onHistoryKey recalls submitted input: Up from the first line of the
// input, Down from the last, so the arrows still move within a multi-line
// draft. A recalled / command keeps the / menu shut.
func (m *Model) onHistoryKey(k string) bool {
	if m.approval != nil {
		return false
	}
	var v string
	var ok bool
	switch {
	case k == "up" && m.input.Line() == 0:
		v, ok = m.hist.prev(m.input.Value())
	case k == "down" && m.input.Line() == m.input.LineCount()-1:
		v, ok = m.hist.next()
	}
	if ok {
		m.input.SetValue(v)
		m.slashHidden = v
	}
	return ok
}

// onCtrlC clears non-empty input without arming the quit; on an empty box a
// second press within quitWindow quits and a slower one shows a hint.
func (m *Model) onCtrlC() tea.Cmd {
	if m.input.Value() != "" {
		m.input.Reset()
		m.lastCtrlC = time.Time{} // clearing is not the first quit press
		return nil
	}
	if m.bang != nil { // stops the owner's ! command, never the chat
		m.bang.cancel()
		return nil
	}
	now, prev := m.o.Now(), m.lastCtrlC
	m.lastCtrlC = now
	if !prev.IsZero() && now.Sub(prev) < quitWindow {
		m.hint = ""
		return m.quit()
	}
	m.hint = quitHint
	if n := m.runningTasks(); n > 0 {
		m.hint = taskCount(n) + " — Ctrl-C again stops them and quits"
	}
	return nil
}

// toggleToolExpand opens or closes the live-region full-output panel for the
// most recent tool result.
func (m *Model) toggleToolExpand() {
	if m.toolExpand {
		m.toolExpand = false
		m.toolExpandOff = 0
		return
	}
	if m.lastTool.Tool == "" || strings.TrimSpace(m.lastTool.Output) == "" {
		m.hint = "no tool output to expand"
		return
	}
	m.toolExpand = true
	m.toolExpandOff = 0
}

// scrollToolExpand moves the expand panel with Up/Down. ok is false when the
// panel is closed so the caller can fall through to input history.
func (m *Model) scrollToolExpand(k string) bool {
	if !m.toolExpand {
		return false
	}
	lines := strings.Count(strings.TrimRight(m.lastTool.Output, "\n"), "\n") + 1
	if strings.TrimRight(m.lastTool.Output, "\n") == "" {
		return true
	}
	maxLines := expandMaxLines
	if m.height > 0 {
		if room := m.height - 8; room > 4 && room < maxLines {
			maxLines = room
		}
	}
	maxOff := max(lines-maxLines, 0)
	switch k {
	case "up":
		if m.toolExpandOff > 0 {
			m.toolExpandOff--
		}
	case "down":
		if m.toolExpandOff < maxOff {
			m.toolExpandOff++
		}
	}
	return true
}

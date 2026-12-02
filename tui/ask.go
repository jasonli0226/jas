package tui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/jasonli0226/jas-agent/core"
)

// askMsg is a question for the owner that takes the input box: a trust
// prompt from a backend call, or the chat's own offer (the /check send).
// The typed answer goes to reply, or to then for a question the chat itself
// asks.
type askMsg struct {
	prompt string
	reply  chan<- string // buffered; exactly one answer
	then   func(ans string) tea.Cmd
}

// cancel ends the question with no answer.
func (q askMsg) cancel() {
	if q.reply != nil {
		close(q.reply)
	}
}

// inputStash is the input box (and any picker) set aside while a prompt
// takes the input.
type inputStash struct {
	draft    string
	picker   *picker
	onPick   func(string) tea.Cmd
	onCancel func() tea.Cmd
}

// stashInput sets the input box and any open picker aside for a prompt.
// Prompts nest (a question, then an approval): only the first one stashes,
// so the owner's draft is never replaced by an empty box.
func (m *Model) stashInput() {
	if m.stash == nil {
		m.stash = &inputStash{draft: m.input.Value(), picker: m.picker, onPick: m.onPick, onCancel: m.onPickCancel}
	}
	m.input.Reset()
	m.picker, m.onPick, m.onPickCancel = nil, nil, nil
}

// restoreInput brings back what stashInput set aside, once no prompt holds
// the input any more.
func (m *Model) restoreInput() {
	s := m.stash
	if s == nil || m.approval != nil || m.ask != nil {
		return
	}
	m.stash = nil
	m.input.SetValue(s.draft)
	m.picker, m.onPick, m.onPickCancel = s.picker, s.onPick, s.onCancel
}

// onAsk opens a question now if no turn runs and no prompt is open, else
// keeps it pending.
func (m *Model) onAsk(msg askMsg) tea.Cmd {
	m.askPending = append(m.askPending, msg)
	return m.openAsk()
}

// canAsk reports whether a pending question may take the input now.
func (m *Model) canAsk() bool {
	return m.ask == nil && m.approval == nil && !m.running() && len(m.askPending) > 0
}

// openAsk opens the oldest pending question when it can.
func (m *Model) openAsk() tea.Cmd {
	if !m.canAsk() {
		return nil
	}
	q := m.askPending[0]
	m.askPending = m.askPending[1:]
	m.ask = &q
	m.stashInput()
	return nil
}

// answerAsk answers the open question with the input's text.
func (m *Model) answerAsk() tea.Cmd {
	ans := m.submitText()
	q := m.ask
	m.input.Reset()
	m.ask = nil
	if q.then != nil {
		m.restoreInput()
		return tea.Batch(q.then(ans), m.openPrompts())
	}
	q.reply <- ans
	m.restoreInput()
	return m.openPrompts()
}

// cancelAsks answers every question with no answer (on quit).
func (m *Model) cancelAsks() {
	if m.ask != nil {
		m.ask.cancel()
		m.ask = nil
	}
	for _, q := range m.askPending {
		q.cancel()
	}
	m.askPending = nil
}

// approvalDone gives the input back after an approval is answered.
func (m *Model) approvalDone() tea.Cmd {
	m.restoreInput()
	return m.openPrompts()
}

// openPrompts opens what waits for the input after a prompt closes: a main
// approval queued behind a researcher's first, then the oldest pending
// question, then the oldest researcher approval, then a delivery offer.
func (m *Model) openPrompts() tea.Cmd {
	var main tea.Cmd
	if len(m.approvalPending) > 0 && m.approvalPending[0].task == 0 {
		if main = m.openParked(); m.approval != nil {
			return main
		}
	}
	ask := m.openAsk()
	return tea.Batch(main, ask, m.openParked(), m.openParkedDelivery())
}

// askPrompt renders the open question.
func (m *Model) askPrompt() string {
	if m.ask == nil {
		return ""
	}
	return boldStyle.Render(ansi.Wrap(core.Sanitize(m.o.Redact(m.ask.prompt)), m.width, ""))
}

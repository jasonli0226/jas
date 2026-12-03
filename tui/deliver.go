package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/tasks"
)

// Delivery modes (the auto_continue_tasks setting).
const (
	deliveryAsk   = "ask"
	deliveryAuto  = "auto"
	deliveryNever = "never"
)

// deliverMsg is a parked offer to send finished task results to the
// agent: the ids are the snapshot the offer will deliver, never a result
// that finished after it armed. auto mode carries no prompt: the same
// message drives the run instead, when the owner is idle.
type deliverMsg struct{ ids []int }

// armDeliveryHeld arms delivery for the results already held when a
// session opens (replay PendingTasks) or when a task finishes while the
// chat is idle, per the auto_continue_tasks setting. It runs on the event
// loop: it only queues and arms the parked tick; the delivery itself
// (DeliverIDs logs) runs on the run's goroutine.
func (m *Model) armDeliveryHeld() tea.Cmd {
	tk := m.liveTasks()
	if tk == nil {
		return nil
	}
	switch m.b.TaskDelivery() {
	case deliveryNever:
		return nil
	case deliveryAuto:
		return m.armAutoDelivery()
	}
	held := tk.Held()
	if len(held) == 0 {
		return nil
	}
	if m.deliver != nil { // an open offer's snapshot is fixed
		return nil
	}
	if len(m.deliveryPending) > 0 { // a parked offer already covers them
		return m.openParkedDelivery()
	}
	ids := make([]int, len(held))
	for i, h := range held {
		ids[i] = h.ID
	}
	m.deliveryPending = append(m.deliveryPending, deliverMsg{ids: ids})
	return m.openParkedDelivery()
}

// armAutoDelivery arms the parked tick that starts an auto delivery run
// once the owner is idle with an empty input. The tick (openParked) is
// shared with the researcher prompts, so only one timer is ever armed.
func (m *Model) armAutoDelivery() tea.Cmd {
	if len(m.liveTasks().Held()) == 0 || m.autoDeliver {
		return nil
	}
	m.autoDeliver = true
	if wait := m.typingWait(); wait > 0 {
		return m.armParkedTick(wait)
	}
	return m.openParkedDelivery()
}

// liveTasks is the open session's task manager, nil when it has none.
func (m *Model) liveTasks() *tasks.Manager {
	if m.live == nil {
		return nil
	}
	return m.live.Tasks
}

// openParkedDelivery opens the oldest parked delivery offer, or an auto
// run, when nothing else holds the input: no run, no prompt, no pending
// question, the input empty and the owner idle — the same gate as a
// researcher's approval (researcherPromptIdle), so a delivery never
// takes the box while the owner types. One shared tick re-checks.
func (m *Model) openParkedDelivery() tea.Cmd {
	if m.quitting || m.reloading {
		return nil
	}
	if m.autoDeliver {
		if m.running() || m.approval != nil || m.ask != nil {
			return nil
		}
		if wait := m.typingWait(); wait > 0 {
			return m.armParkedTick(wait)
		}
		m.autoDeliver = false
		return m.deliverRun(m.autoDeliverIDs())
	}
	for len(m.deliveryPending) > 0 {
		if m.running() || m.approval != nil || m.ask != nil || len(m.askPending) > 0 {
			return nil
		}
		if wait := m.typingWait(); wait > 0 {
			return m.armParkedTick(wait)
		}
		m.deliver = &m.deliveryPending[0]
		m.deliveryPending = m.deliveryPending[1:]
		return nil // the prompt renders; Enter answers it
	}
	return nil
}

// autoDeliverIDs is the union of the held ids an auto run takes: every
// result held when the run starts.
func (m *Model) autoDeliverIDs() []int {
	held := m.liveTasks().Held()
	ids := make([]int, len(held))
	for i, h := range held {
		ids[i] = h.ID
	}
	return ids
}

// answerDelivery answers the open delivery offer with the input's text:
// y sends the results to the agent (a turn starts on them), anything
// else keeps them held — and, since anything but y or a command is a
// plain message, sends that text as a new run, which the held results
// ride in front of. Commands are refused like a researcher's prompt:
// answer first.
func (m *Model) answerDelivery() tea.Cmd {
	text := m.submitText()
	m.input.Reset()
	if strings.HasPrefix(text, "/") {
		m.hint = "answer first (y to send the results, anything else keeps them); commands work after"
		return nil
	}
	offer := m.deliver
	m.deliver = nil
	m.restoreInput()
	if isYes(text) {
		return tea.Batch(m.deliverRun(offer.ids), m.openPrompts())
	}
	// n or no: dismiss but re-arm, so a result that finishes while the offer
	// is open is still re-offered on the next idle moment, and in ask mode
	// the still-held results can prompt again after a decline.
	if a := strings.ToLower(strings.TrimSpace(text)); a == "n" || a == "no" {
		return tea.Batch(m.armDeliveryHeld(), m.openPrompts())
	}
	// Other free text is a plain message (the offer's results ride it in
	// front, held as before); empty (bare Enter) just dismisses.
	m.resolveDelivery()
	if strings.TrimSpace(text) == "" {
		return m.openPrompts()
	}
	m.hist.add(text)
	shown := m.tr.User(text)
	m.tipURL(text)
	if note, label := m.takeNotes(); note != "" {
		shown = append(shown, m.tr.Notice(dimStyle.Render("("+label+" attached)"))...)
		return m.startRun(note+"\n\n"+text, shown)
	}
	return tea.Batch(m.startRun(text, shown), m.openPrompts())
}

// dismissDelivery closes the open delivery offer without an answer (Esc,
// Ctrl-C, quit): the results stay held, exactly as before the offer.
func (m *Model) dismissDelivery() {
	m.deliver = nil
	m.restoreInput()
}

// deliverRun delivers the results for ids (only those still held) and
// starts a run on them. DeliverIDs logs, so it runs on the goroutine; a
// racing inject may have taken some ids, and if nothing is left there is
// no run at all.
func (m *Model) deliverRun(ids []int) tea.Cmd {
	tk := m.liveTasks()
	if tk == nil || len(ids) == 0 {
		return nil
	}
	gen, s := m.gen, m.live.Session
	ids = slices.Clone(ids)
	shown := append(m.tr.User("[background task results]"),
		m.tr.Notice(dimStyle.Render("(task results attached)"))...)
	m.spawn(false, func(ctx context.Context) tea.Msg {
		note, _ := tk.DeliverIDs(ids, "message")
		if note == "" {
			// A racing delivery took them: nothing to send, but the run must
			// still end, or the loader spins forever.
			return runDoneMsg{gen: gen, res: core.TurnResult{Status: "ok"}}
		}
		res, err := s.Send(ctx, note)
		return runDoneMsg{gen: gen, res: res, err: err}
	})
	return tea.Batch(m.print(shown...), m.armTick())
}

// resolveDelivery ends every armed delivery offer and cancels the auto
// arm: a run is starting (the owner's message, a check send, a
// follow-up), and the held results ride it through the message prepend.
func (m *Model) resolveDelivery() {
	m.deliveryPending = nil
	m.autoDeliver = false
	m.deliver = nil
}

// deliveryPrompt is the line the open offer shows.
func (m *Model) deliveryPrompt(ids []int) string {
	listed := make([]string, len(ids))
	for i, id := range ids {
		listed[i] = fmt.Sprintf("#%d", id)
	}
	subject := "task " + strings.Join(listed, ", ") + " finished"
	if len(ids) > 1 {
		subject = "tasks " + strings.Join(listed, ", ") + " finished"
	}
	return subject + " — send results to the agent? [y/N]"
}

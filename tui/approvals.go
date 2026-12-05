package tui

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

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
	if msg.always {
		m.tip(hintApproval, "y allows once · a or always allows matching calls until jas quits · other text denies and steers")
	} else {
		m.tip(hintOnce, "y allows once (this call can't be remembered) · other text denies and steers")
	}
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
			m.hint = "answer the approval first (" + m.approvalChoices() + ") or /tasks stop <n>; commands work after"
			return nil
		}
		m.hint = "answer the approval first (" + m.approvalChoices() + "); commands work after"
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

// approvalChoices names the answers the open prompt offers.
func (m *Model) approvalChoices() string {
	if m.approval != nil && m.approval.always {
		return "y, N, a or always"
	}
	return "y or N"
}

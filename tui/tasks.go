package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/tasks"
)

const (
	bgHint        = "/bg ! <command> starts a background shell job"
	bgLocalHint   = "/bg !! is not supported; use /bg ! <command>"
	tasksOffHint  = "background tasks are unavailable in this session"
	ownerTaskBy   = "owner"
	noTasksNotice = "no background tasks"
)

// taskStartedMsg reports a /bg start: the error is ErrLimit or a start failure.
type taskStartedMsg struct{ err error }

// cmdBg starts an owner shell job: "/bg ! <command>". Like !, it needs no
// approval and has no deny floor.
func (m *Model) cmdBg(arg string) tea.Cmd {
	if m.live == nil || m.live.Tasks == nil {
		m.hint = tasksOffHint
		return nil
	}
	if !isBang(arg) {
		m.hint = bgHint
		return nil
	}
	command, local := parseBang(arg)
	if local { // a job's result always goes to the agent: !! can't hold
		m.hint = bgLocalHint
		return nil
	}
	if command == "" {
		m.hint = bgHint
		return nil
	}
	tk := m.live.Tasks
	// StartShell logs: it runs here, never inside Update.
	return func() tea.Msg {
		_, err := tk.StartShell(command, tasks.DefaultShellTimeout, ownerTaskBy)
		return taskStartedMsg{err: err}
	}
}

// onTaskStarted prints a failed start; a successful one prints through its
// task_started event.
func (m *Model) onTaskStarted(msg taskStartedMsg) tea.Cmd {
	if msg.err == nil {
		return nil
	}
	return m.print(errStyle.Render(m.clean(msg.err.Error())))
}

// cmdTasks lists tasks, shows one's output tail ("/tasks 1") or stops one
// ("/tasks stop 1").
func (m *Model) cmdTasks(arg string) tea.Cmd {
	if m.live == nil || m.live.Tasks == nil {
		return m.notice(noTasksNotice)
	}
	fields := strings.Fields(arg)
	switch {
	case len(fields) == 0:
		return m.listTasks()
	case len(fields) == 2 && fields[0] == "stop":
		return m.stopTask(fields[1])
	case len(fields) == 1:
		return m.taskOutput(fields[0])
	}
	return m.notice("usage: /tasks · /tasks <n> · /tasks stop <n>")
}

func (m *Model) listTasks() tea.Cmd {
	list := m.live.Tasks.List()
	if len(list) == 0 {
		return m.notice(noTasksNotice)
	}
	lines := make([]string, len(list))
	for i, t := range list {
		lines[i] = tasks.StatusLine(t)
	}
	return m.notice(lines...)
}

func (m *Model) stopTask(id string) tea.Cmd {
	n, err := strconv.Atoi(id)
	if err != nil {
		return m.notice("usage: /tasks stop <n>")
	}
	if err := m.live.Tasks.Stop(n); err != nil { // only cancels: no logging
		return m.print(errStyle.Render(m.clean(err.Error())))
	}
	return m.notice(fmt.Sprintf("stopping task #%d", n))
}

// taskOutput prints a task's row and the tail of its log. The log is raw, so
// it is redacted and sanitized like a ! command's output.
func (m *Model) taskOutput(id string) tea.Cmd {
	n, err := strconv.Atoi(id)
	if err != nil {
		return m.notice("usage: /tasks <n>")
	}
	t, ok := m.live.Tasks.Get(n)
	if !ok {
		return m.notice(fmt.Sprintf("unknown task #%d", n))
	}
	out, err := m.live.Tasks.Output(n, -1, core.DefaultMaxOutput)
	if err != nil {
		return m.print(errStyle.Render(m.clean(err.Error())))
	}
	blocks := m.tr.Notice(dimStyle.Render(m.clean(tasks.StatusLine(t))))
	lines := strings.Split(strings.TrimRight(m.o.Redact(out), "\n"), "\n")
	if skipped := len(lines) - transcriptPreviewLines; skipped > 0 {
		blocks = append(blocks, dimStyle.Render(fmt.Sprintf("… %d earlier lines", skipped)))
		lines = lines[skipped:]
	}
	blocks = append(blocks, outputPreview("shell", strings.Join(lines, "\n"), m.tr.Width)...)
	return m.print(blocks...)
}

// runningTasks counts this session's running background tasks.
func (m *Model) runningTasks() int {
	if m.live == nil || m.live.Tasks == nil {
		return 0
	}
	return m.live.Tasks.Running()
}

// taskCount words n running tasks: "1 task running", "2 tasks running".
func taskCount(n int) string {
	if n == 1 {
		return "1 task running"
	}
	return fmt.Sprintf("%d tasks running", n)
}

const keptRunningNotice = "kept running; nothing changed"

// confirmStopTasks runs then, first asking when background tasks are running:
// a yes runs then (the old session's close stops the tasks), anything else
// leaves everything as it was.
func (m *Model) confirmStopTasks(verb string, then func() tea.Cmd) tea.Cmd {
	n := m.runningTasks()
	if n == 0 {
		return then()
	}
	return m.onAsk(askMsg{
		prompt: fmt.Sprintf("%s — stop them and %s? [y/N]", taskCount(n), verb),
		then: func(ans string) tea.Cmd {
			if isYes(ans) {
				return then()
			}
			return m.notice(keptRunningNotice)
		},
	})
}

// cmdQuit quits; an idle chat with running tasks asks first. During a turn it
// quits at once, like Ctrl-C twice.
func (m *Model) cmdQuit(string) tea.Cmd {
	if m.running() {
		return m.quit()
	}
	return m.confirmStopTasks("quit", m.quit)
}

// taskLine is the transcript line for a task event, "" for one that prints
// nothing. Labels come from the event: sanitized here.
func taskLine(typ string, data map[string]any) string {
	id := intField(data, "task_id")
	switch typ {
	case core.EvTaskStarted:
		label, _ := data["label"].(string)
		line := fmt.Sprintf("▸ shell#%d started: %s", id, core.Sanitize(label))
		if by, _ := data["by"].(string); by == ownerTaskBy {
			line += " (you)"
		}
		return line
	case core.EvTaskFinished:
		return taskFinishedLine(id, data)
	case core.EvTaskDelivered:
		return fmt.Sprintf("(task #%d result sent to the agent)", id)
	}
	return ""
}

func taskFinishedLine(id int, data map[string]any) string {
	state, _ := data["state"].(string)
	dur := (time.Duration(intField(data, "duration_ms")) * time.Millisecond).Round(time.Second)
	view := fmt.Sprintf(" — /tasks %d to view", id)
	switch state {
	case string(tasks.StateDone):
		return fmt.Sprintf("✓ shell#%d done (%s)%s", id, dur, view)
	case string(tasks.StateFailed):
		if data["exit_code"] == nil { // it could not start: no exit status
			return fmt.Sprintf("✗ shell#%d failed (%s)%s", id, dur, view)
		}
		return fmt.Sprintf("✗ shell#%d exit %d (%s)%s", id, intField(data, "exit_code"), dur, view)
	case string(tasks.StateStopped):
		return fmt.Sprintf("■ shell#%d stopped (%s)", id, dur)
	case string(tasks.StateTimedOut):
		return fmt.Sprintf("✗ shell#%d timed out (%s)%s", id, dur, view)
	}
	return fmt.Sprintf("✗ shell#%d %s (%s)%s", id, core.Sanitize(state), dur, view)
}

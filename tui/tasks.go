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
	bgHint        = "/bg <question> starts a researcher · /bg ! <command> a shell job"
	bgLocalHint   = "/bg !! is not supported; use /bg ! <command>"
	tasksOffHint  = "background tasks are unavailable in this session"
	ownerTaskBy   = "owner"
	noTasksNotice = "no background tasks"

	// defaultTaskKind is the kind of events logged before kinds were named.
	defaultTaskKind = "shell"

	// kindResearch is the kind of a researcher task.
	kindResearch = "research"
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
		return m.bgResearch(strings.TrimSpace(arg))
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

// bgResearch starts an owner researcher: "/bg <question>".
func (m *Model) bgResearch(prompt string) tea.Cmd {
	if prompt == "" {
		m.hint = bgHint
		return nil
	}
	tk := m.live.Tasks
	// StartResearch logs: it runs here, never inside Update.
	return func() tea.Msg {
		_, err := tk.StartResearch(prompt, ownerTaskBy)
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
	offset := -1 // a shell log's tail
	if t.Kind == kindResearch {
		offset = 0 // a report reads from its start
	}
	out, err := m.live.Tasks.Output(n, offset, core.DefaultMaxOutput)
	if err != nil {
		return m.print(errStyle.Render(m.clean(err.Error())))
	}
	blocks := m.tr.Notice(dimStyle.Render(m.clean(tasks.StatusLine(t))))
	text := m.o.Redact(out)
	if t.Kind == kindResearch {
		blocks = append(blocks, reportLines(text, m.tr.Width, m.clean(t.LogPath))...)
		return m.print(blocks...)
	}
	lines := strings.Split(strings.TrimRight(text, "\n"), "\n")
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

// taskKind is the event's task kind; old logs carry none and were shell jobs.
func taskKind(data map[string]any) string {
	if k, _ := data["kind"].(string); k != "" {
		return core.Sanitize(k)
	}
	return defaultTaskKind
}

// taskLine is the transcript line for a task event, "" for one that prints
// nothing. Labels come from the event: sanitized here.
func taskLine(typ string, data map[string]any) string {
	id := intField(data, "task_id")
	switch typ {
	case core.EvTaskStarted:
		label, _ := data["label"].(string)
		line := fmt.Sprintf("▸ %s#%d started: %s", taskKind(data), id, core.Sanitize(label))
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
	name := fmt.Sprintf("%s#%d", taskKind(data), id)
	dur := (time.Duration(intField(data, "duration_ms")) * time.Millisecond).Round(time.Second)
	view := fmt.Sprintf(" — /tasks %d to view", id)
	switch state {
	case string(tasks.StateDone):
		return fmt.Sprintf("✓ %s done (%s)%s", name, dur, view)
	case string(tasks.StateFailed):
		if reason, _ := data["reason"].(string); reason != "" {
			return fmt.Sprintf("✗ %s failed: %s (%s)%s", name, core.Sanitize(reason), dur, view)
		}
		if data["exit_code"] == nil { // it could not start: no exit status
			return fmt.Sprintf("✗ %s failed (%s)%s", name, dur, view)
		}
		return fmt.Sprintf("✗ %s exit %d (%s)%s", name, intField(data, "exit_code"), dur, view)
	case string(tasks.StateStopped):
		// A synthesized stop (replay) has no start time in the payload:
		// no (0s) parenthetical, only a live stop shows its run time.
		if dur == 0 {
			return fmt.Sprintf("■ %s stopped", name)
		}
		return fmt.Sprintf("■ %s stopped (%s)", name, dur)
	case string(tasks.StateTimedOut):
		return fmt.Sprintf("✗ %s timed out (%s)%s", name, dur, view)
	}
	return fmt.Sprintf("✗ %s %s (%s)%s", name, core.Sanitize(state), dur, view)
}

// reportPreviewLines caps the rendered lines /tasks <n> shows of a
// researcher's report; the rest is in its report file.
const reportPreviewLines = 40

// reportLines lays a researcher's (already redacted) report out like assistant
// text, with markdown and tables, capped at reportPreviewLines lines; the
// more-note names path (already cleaned), the report file.
func reportLines(report string, width int, path string) []string {
	var st mdStream
	raws := st.Feed(cleanText(report) + "\n")
	if last, ok := st.Flush(); ok {
		raws = append(raws, last)
	}
	var lines []string
	for i, raw := range raws {
		if i > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, strings.Split(renderBlock(raw, max(width, 0)), "\n")...)
	}
	if more := len(lines) - reportPreviewLines; more > 0 {
		lines = append(lines[:reportPreviewLines],
			dimStyle.Render(fmt.Sprintf("… %d more lines — the whole report is in %s", more, path)))
	}
	return []string{strings.Join(lines, "\n")}
}

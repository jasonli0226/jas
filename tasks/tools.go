package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/tools"
)

const agentBy = "agent"

// Tools returns the agent-facing background task tools backed by m;
// task_research only when m can start researchers.
func Tools(m *Manager) []core.Tool {
	out := []core.Tool{taskShell{m}}
	if m.research != nil {
		out = append(out, taskResearch{m})
	}
	return append(out, taskStatus{m}, taskOutput{m}, taskStop{m})
}

func errRes(format string, a ...any) (core.Result, error) {
	return core.Result{Output: fmt.Sprintf(format, a...), IsError: true}, nil
}

// taskErr turns a manager error into an error result naming the task.
func taskErr(id int, err error) (core.Result, error) {
	if errors.Is(err, ErrUnknown) {
		return errRes("unknown task #%d", id)
	}
	return errRes("%v", err)
}

type taskShell struct{ m *Manager }

func (taskShell) Name() string { return core.TaskShellTool }
func (taskShell) Description() string {
	return "Run a shell command in the background in the project root. Prefer this over shell for a command that runs long or that the owner wants in the background, such as a server, a watch or a slow test run. Its result is sent to you automatically when it ends: do not poll task_status. Use task_output to see output so far."
}
func (taskShell) Kind() core.Kind { return core.Mutating }
func (taskShell) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"command":{"type":"string","description":"The command line to run."},` +
		`"timeout_seconds":{"type":"integer","description":"Timeout in seconds (default 1800; 0 means no timeout)."}},` +
		`"required":["command"]}`)
}

func (t taskShell) Call(_ context.Context, p core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	timeoutSecs := int(DefaultShellTimeout / time.Second)
	var a struct {
		Command string `json:"command"`
		Timeout *int   `json:"timeout_seconds"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return errRes("invalid arguments: %v", err)
	}
	if a.Timeout != nil {
		timeoutSecs = *a.Timeout
	}
	if strings.TrimSpace(a.Command) == "" {
		return errRes("command is required")
	}
	if timeoutSecs < 0 {
		return errRes("timeout_seconds must not be negative")
	}
	if tools.BlockedCommand(p, a.Command) {
		return core.Result{Output: tools.BlockedMessage, IsError: true, Denied: true}, nil
	}
	task, err := t.m.StartShell(a.Command, time.Duration(timeoutSecs)*time.Second, agentBy)
	if errors.Is(err, ErrLimit) {
		return errRes("%v", err)
	}
	if err != nil {
		return errRes("could not start task: %v", err)
	}
	return core.Result{Output: fmt.Sprintf("started task #%d (shell): %s. Its result is sent to you when it ends; do not poll. task_output %d shows output so far.", task.ID, a.Command, task.ID)}, nil
}

type taskResearch struct{ m *Manager }

func (taskResearch) Name() string { return "task_research" }
func (taskResearch) Description() string {
	return "Start a background researcher on a self-contained question that would take many reads to answer. The researcher is read-only: it cannot edit files. Its report is sent to you automatically when it ends: do not poll task_status."
}

// The researcher's own shell calls are gated, so starting one is read-only.
func (taskResearch) Kind() core.Kind { return core.ReadOnly }
func (taskResearch) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"prompt":{"type":"string","description":"The question to research, with the context the researcher needs."}},` +
		`"required":["prompt"]}`)
}

func (t taskResearch) Call(_ context.Context, _ core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	var a struct {
		Prompt string `json:"prompt"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return errRes("invalid arguments: %v", err)
	}
	if strings.TrimSpace(a.Prompt) == "" {
		return errRes("prompt is required")
	}
	task, err := t.m.StartResearch(a.Prompt, agentBy)
	if err != nil {
		if errors.Is(err, ErrLimit) || errors.Is(err, ErrNoResearch) {
			return errRes("%v", err)
		}
		return errRes("could not start researcher: %v", err)
	}
	return core.Result{Output: fmt.Sprintf("started research task #%d; its report arrives on its own", task.ID)}, nil
}

type taskStatus struct{ m *Manager }

func (taskStatus) Name() string { return "task_status" }
func (taskStatus) Description() string {
	return "List background tasks with their state. Results of finished tasks arrive on their own; do not poll this."
}
func (taskStatus) Kind() core.Kind { return core.ReadOnly }
func (taskStatus) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"id":{"type":"integer","description":"Show only this task."}}}`)
}

func (t taskStatus) Call(_ context.Context, _ core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	var a struct {
		ID *int `json:"id"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return errRes("invalid arguments: %v", err)
	}
	var list []Task
	if a.ID != nil {
		task, ok := t.m.Get(*a.ID)
		if !ok {
			return taskErr(*a.ID, ErrUnknown)
		}
		list = []Task{task}
	} else {
		list = t.m.List()
	}
	if len(list) == 0 {
		return core.Result{Output: "no background tasks"}, nil
	}
	lines := make([]string, len(list))
	for i, task := range list {
		lines[i] = StatusLine(task)
	}
	return core.Result{Output: strings.Join(lines, "\n")}, nil
}

// StatusLine is a task as one line, shared by task_status and /tasks.
func StatusLine(t Task) string {
	state := strings.ReplaceAll(string(t.State), "_", " ")
	if t.State == StateFailed && t.ExitCode != nil {
		state += fmt.Sprintf(" exit %d", *t.ExitCode)
	}
	dur := ""
	if !t.Started.IsZero() {
		// Pre-resume tasks have no times: no duration, not an absurd one.
		end := t.Ended
		if end.IsZero() {
			end = time.Now()
		}
		dur = " " + end.Sub(t.Started).Round(time.Second).String()
	}
	return fmt.Sprintf("#%d %s %s%s  %s", t.ID, t.Kind, state, dur, t.Label)
}

type taskOutput struct{ m *Manager }

func (taskOutput) Name() string { return "task_output" }
func (taskOutput) Description() string {
	return "Show a background task's output so far. Without offset it returns the tail; with offset it returns that byte range of the log."
}
func (taskOutput) Kind() core.Kind { return core.ReadOnly }
func (taskOutput) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"id":{"type":"integer","description":"The task number."},` +
		`"offset":{"type":"integer","description":"Byte offset to start from (default: the tail)."},` +
		`"limit":{"type":"integer","description":"Maximum bytes to return (default and max: the output limit)."}},` +
		`"required":["id"]}`)
}

func (t taskOutput) Call(_ context.Context, p core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	var a struct {
		ID     *int `json:"id"`
		Offset *int `json:"offset"`
		Limit  int  `json:"limit"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return errRes("invalid arguments: %v", err)
	}
	if a.ID == nil {
		return errRes("id is required")
	}
	maxOut := p.OutputLimit()
	limit := a.Limit
	if limit <= 0 || limit > maxOut {
		limit = maxOut
	}
	offset := -1
	if a.Offset != nil {
		if *a.Offset < 0 {
			return errRes("offset must not be negative")
		}
		offset = *a.Offset
	}
	out, err := t.m.Output(*a.ID, offset, limit)
	if err != nil {
		return taskErr(*a.ID, err)
	}
	// A slice can cut a rune in half; keep the text valid UTF-8 like shell does.
	return core.Result{Output: strings.ToValidUTF8(out, "�")}, nil
}

type taskStop struct{ m *Manager }

func (taskStop) Name() string { return "task_stop" }
func (taskStop) Description() string {
	return "Stop a running background task. A finished or unknown task is an error."
}

// Stopping a job changes the world (it may be the owner's dev server), so
// task_stop is gated like any other mutating tool.
func (taskStop) Kind() core.Kind { return core.Mutating }
func (taskStop) Schema() json.RawMessage {
	return json.RawMessage(`{"type":"object","properties":{` +
		`"id":{"type":"integer","description":"The task number."}},` +
		`"required":["id"]}`)
}

func (t taskStop) Call(_ context.Context, _ core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	var a struct {
		ID *int `json:"id"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return errRes("invalid arguments: %v", err)
	}
	if a.ID == nil {
		return errRes("id is required")
	}
	if err := t.m.Stop(*a.ID); err != nil {
		return taskErr(*a.ID, err)
	}
	return core.Result{Output: fmt.Sprintf("stopping task #%d", *a.ID)}, nil
}

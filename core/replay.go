package core

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/jasonli0226/jas-agent/providers"
)

// This file holds the state folding of a session file back into a
// conversation: Replay and the replayer that folds events into messages. The
// line scanner lives in replay_log.go; the session picker in replay_list.go.

const (
	// interruptedOutput stands in for a tool call that never logged a result.
	interruptedOutput = "interrupted: jas stopped while this call was running; it may have partly run. Inspect the current state before retrying."
	// notRunOutput stands in for a tool call that never logged tool_started.
	notRunOutput  = "not run: jas stopped before this call started; it had no effect."
	firstMsgRunes = 80
)

// ReplayState is a session file turned back into a conversation.
type ReplayState struct {
	Messages []providers.Message
	// MessageIDs[i] is the id of the event Messages[i] came from, for
	// compaction's first_kept_id. A tool-results message takes the id of its
	// first logged tool_result, or "" when replay synthesized every result.
	MessageIDs []string
	Model      string   // last session_started/session_resumed/model_changed model
	BaseURL    string   // base_url of the last session_started/session_resumed/model_changed that has one
	Provider   string   // provider of the last session_started/session_resumed/model_changed that has one
	Root       string   // session_started.root
	Title      string   // last session_titled title, else session_started.title
	Profile    string   // the profile the session was last on (session_started/session_resumed profile, profile_changed to)
	Notices    []string // e.g. "ignored unreadable line 41"
	// Interrupted lists tool calls with no logged result, which replay
	// answered with interruptedOutput. ResumeSession logs them as results.
	Interrupted []InterruptedCall
	// PendingShell lists the ! commands logged after the last user message:
	// their output was waiting for the next message when the session stopped.
	PendingShell []ShellRun
	// PendingTasks lists finished background tasks whose result was never
	// delivered to the agent, in finish order. MaxTaskID is the highest task
	// id any task event named, so a resumed session does not reuse one.
	PendingTasks []PendingTask
	MaxTaskID    int
	// TaskEvents lists every task event in file order, ending with a
	// synthesized stopped task_finished per task that was still running
	// when the chat ended, so a resume can reprint the transcript lines.
	TaskEvents []TaskEvent
}

// InterruptedCall is a tool call that never logged a result. Status is
// "interrupted" when it started and "not_run" when it never did; Output is the
// result text replay gave it.
type InterruptedCall struct{ ID, Tool, Status, Output string }

// replayLine is one event line: the header plus every payload field replay uses.
type replayLine struct {
	V        int         `json:"v"`
	ID       string      `json:"id"`
	Type     string      `json:"type"`
	TS       time.Time   `json:"ts"`
	Model    string      `json:"model"`
	BaseURL  string      `json:"base_url"`
	Provider string      `json:"provider"`
	Root     string      `json:"root"`
	Title    string      `json:"title"`
	Profile  string      `json:"profile"` // session_started, session_resumed
	To       string      `json:"to"`      // profile_changed
	Content  []wireBlock `json:"content"`
	CallID   string      `json:"call_id"`
	Status   string      `json:"status"`
	Output   string      `json:"output"`
	Text     string      `json:"text"`
	// compaction payload
	Summary     string `json:"summary"`
	FirstKeptID string `json:"first_kept_id"`
	// shell_ran payload (Output above is shared; its int exit_code is
	// TaskExit, dereferenced, since json fills only one same-tagged field)
	Command   string `json:"command"`
	Error     string `json:"error"`
	Cancelled bool   `json:"cancelled"`
	Truncated bool   `json:"truncated"`
	Local     bool   `json:"local"`
	// task_started / task_finished / task_delivered payload
	TaskID     int    `json:"task_id"`
	Result     string `json:"result"`
	Kind       string `json:"kind"`
	Label      string `json:"label"`
	By         string `json:"by"`
	Log        string `json:"log"`
	State      string `json:"state"`
	TaskExit   *int   `json:"exit_code"` // shell_ran's int, and task_finished's pointer (null when stopped or timed out)
	StopReason string `json:"stop_reason"`
	Outcome    string `json:"outcome"`
	DurationMS int64  `json:"duration_ms"`
	Reason     string `json:"reason"`
	InTokens   int    `json:"in_tokens"`
	OutTokens  int    `json:"out_tokens"`
	Via        string `json:"via"`
}

// Replay rebuilds the conversation from a session file. It fails when the
// file can't be opened, holds no session_started, or has an event from a newer
// schema version; damaged lines are skipped with a notice, and a missing
// session_ended is normal (a crash).
func Replay(path string) (ReplayState, error) {
	f, err := os.Open(path)
	if err != nil {
		return ReplayState{}, fmt.Errorf("open session: %w", err)
	}
	defer f.Close()

	rp := &replayer{}
	sc := newLogScanner(f)
	n := 0
	for {
		line, over, ok := sc.next()
		if !ok {
			break
		}
		n++
		if over {
			rp.notef("ignored oversized line %d (over %d bytes)", n, maxLogLine)
			continue
		}
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}
		var ev replayLine
		if json.Unmarshal(line, &ev) != nil || ev.Type == "" {
			rp.notef("ignored unreadable line %d", n)
			continue
		}
		if ev.V > eventVersion {
			return ReplayState{}, fmt.Errorf("session %s line %d has event version %d; it was written by a newer jas (this one reads version %d)", path, n, ev.V, eventVersion)
		}
		rp.apply(n, ev)
	}
	if err := sc.Err(); err != nil {
		rp.notef("stopped reading after line %d: %v", n, err)
	}
	rp.stopRunningTasks()
	rp.flushResults(true)
	if !rp.started {
		return ReplayState{}, fmt.Errorf("session %s has no session_started event", path)
	}
	return rp.st, nil
}

// replayer folds events into messages. Tool results are held back until the
// next message event so they can be emitted as one user message in the
// assistant's tool_use order.
type replayer struct {
	st       ReplayState
	started  bool
	order    []string                          // tool_use ids awaiting results, in call order
	names    map[string]string                 // tool_use id → tool name
	results  map[string]providers.ContentBlock // results seen so far
	firstID  string                            // event id of the first result seen
	ran      map[string]bool                   // tool_use ids with a tool_started event
	injected []string                          // injected texts for the pending results message
}

func (r *replayer) notef(format string, a ...any) {
	r.st.Notices = append(r.st.Notices, fmt.Sprintf(format, a...))
}

// setEndpoint keeps the latest provider and base_url; events logged before
// they were recorded (a model_changed with only a model) keep the earlier ones.
func (r *replayer) setEndpoint(ev replayLine) {
	if ev.BaseURL != "" {
		r.st.BaseURL = ev.BaseURL
	}
	if ev.Provider != "" {
		r.st.Provider = ev.Provider
	}
}

// setProfile records the profile an event put the session on; "" (a log
// from before profiles) leaves it alone.
func (r *replayer) setProfile(name string) {
	if name != "" {
		r.st.Profile = name
	}
}

func (r *replayer) apply(line int, ev replayLine) {
	switch ev.Type {
	case EvSessionStarted:
		if !r.started {
			r.st.Root, r.st.Title = ev.Root, ev.Title
		}
		r.started = true
		r.setModel(ev.Model)
		r.setEndpoint(ev)
		r.setProfile(ev.Profile)
	case EvSessionResumed:
		r.setModel(ev.Model)
		r.setEndpoint(ev)
		r.setProfile(ev.Profile)
	case EvProfileChanged:
		r.setProfile(ev.To)
	case EvModelChanged:
		r.setModel(ev.Model)
		r.setEndpoint(ev)
	case EvSessionTitled:
		r.st.Title = ev.Title
	case EvUserMessage:
		r.st.PendingShell = nil // the message carried them
		r.flushResults(false)
		if n := len(r.st.Messages); n > 0 && plainUser(r.st.Messages[n-1]) {
			// jas stopped before the model answered the previous one: the
			// live session merged them the same way (Session.addUser).
			r.st.Messages[n-1].Content = append(r.st.Messages[n-1].Content, fromWire(ev.Content)...)
			return
		}
		r.add(ev.ID, providers.RoleUser, ev.Content)
	case EvAssistantMessage:
		r.flushResults(false)
		if ev.Content == nil {
			r.notef("skipped assistant message at line %d: no stored content", line)
			return
		}
		r.add(ev.ID, providers.RoleAssistant, ev.Content)
		r.expectResults(ev.Content)
	case EvCompaction:
		r.compact(line, ev)
	case EvToolStarted:
		if slices.Contains(r.order, ev.CallID) {
			r.ran[ev.CallID] = true
		}
	case EvToolResult:
		r.recordResult(ev)
	case EvInjected, EvLoopNote:
		if len(r.order) > 0 && ev.Text != "" {
			r.injected = append(r.injected, ev.Text)
		}
	case EvShellRan:
		if !ev.Local {
			r.st.PendingShell = append(r.st.PendingShell, ShellRun{
				Command: ev.Command, Output: ev.Output, ExitCode: exitOf(ev.TaskExit),
				Error: ev.Error, Cancelled: ev.Cancelled, Truncated: ev.Truncated,
			})
		}
	case EvTaskStarted:
		r.st.MaxTaskID = max(r.st.MaxTaskID, ev.TaskID)
		r.st.TaskEvents = append(r.st.TaskEvents, TaskEvent{
			Type: EvTaskStarted, ID: ev.TaskID, Kind: ev.Kind, Label: ev.Label,
			By: ev.By, Log: ev.Log,
		})
	case EvTaskFinished:
		r.st.MaxTaskID = max(r.st.MaxTaskID, ev.TaskID)
		outcome := ev.Outcome
		if outcome == "" { // an old log predates outcome (#314)
			outcome = OutcomeOf(ev.State, ev.TaskExit)
		}
		r.st.TaskEvents = append(r.st.TaskEvents, TaskEvent{
			Type: EvTaskFinished, ID: ev.TaskID, Kind: ev.Kind, State: ev.State,
			ExitCode: ev.TaskExit, StopReason: ev.StopReason, Outcome: outcome,
			Duration: ev.DurationMS, Reason: ev.Reason,
			InTokens: ev.InTokens, OutTokens: ev.OutTokens,
		})
		r.st.PendingTasks = append(r.st.PendingTasks, PendingTask{ID: ev.TaskID, Text: ev.Result})
	case EvTaskDelivered:
		r.st.MaxTaskID = max(r.st.MaxTaskID, ev.TaskID)
		r.st.TaskEvents = append(r.st.TaskEvents, TaskEvent{Type: EvTaskDelivered, ID: ev.TaskID, Via: ev.Via})

		r.st.PendingTasks = slices.DeleteFunc(r.st.PendingTasks, func(p PendingTask) bool { return p.ID == ev.TaskID })
	}
}

// compact replaces the history before first_kept_id with the summary, as the
// live session did. An unknown id leaves the history alone.
func (r *replayer) compact(line int, ev replayLine) {
	r.flushResults(false)
	idx := slices.Index(r.st.MessageIDs, ev.FirstKeptID)
	if ev.FirstKeptID == "" || idx < 0 {
		r.notef("ignored compaction at line %d: first kept message not found", line)
		return
	}
	r.st.Messages = append([]providers.Message{summaryMessage(ev.Summary)}, r.st.Messages[idx:]...)
	r.st.MessageIDs = append([]string{ev.ID}, r.st.MessageIDs[idx:]...)
}

// exitOf is a shell_ran's exit code, 0 when its omitempty left it out.
func exitOf(code *int) int {
	if code == nil {
		return 0
	}
	return *code
}

// stopRunningTasks appends a stopped task_finished for every task_started
// with no task_finished: the chat's close killed it, so it cannot still be
// running (design §153). kind defaults to shell, as taskKind does.
//
// The synthesized events append at the end of TaskEvents rather than in
// chronological position, so with multiple crashes an older task's stop can
// land after newer tasks' events; harmless, since each line names its id.
func (r *replayer) stopRunningTasks() {
	finished := map[int]bool{}
	for _, ev := range r.st.TaskEvents {
		if ev.Type == EvTaskFinished {
			finished[ev.ID] = true
		}
	}
	for _, ev := range r.st.TaskEvents {
		if ev.Type != EvTaskStarted || finished[ev.ID] {
			continue
		}
		kind := ev.Kind
		if kind == "" {
			kind = "shell"
		}
		r.st.TaskEvents = append(r.st.TaskEvents, TaskEvent{
			Type: EvTaskFinished, ID: ev.ID, Kind: kind, State: TaskStopped,
			Outcome: OutcomeUnconfirmed, StopReason: "session-ended",
			Label: ev.Label, By: ev.By, Log: ev.Log,
		})
	}
}

func (r *replayer) setModel(m string) {
	if m != "" {
		r.st.Model = m
	}
}

func (r *replayer) add(id string, role providers.Role, content []wireBlock) {
	r.st.Messages = append(r.st.Messages, providers.Message{Role: role, Content: fromWire(content)})
	r.st.MessageIDs = append(r.st.MessageIDs, id)
}

func (r *replayer) expectResults(content []wireBlock) {
	r.names = map[string]string{}
	for _, b := range content {
		if b.Type == providers.BlockToolUse {
			r.order = append(r.order, b.ToolUseID)
			r.names[b.ToolUseID] = b.Name
		}
	}
	r.results = map[string]providers.ContentBlock{}
	r.ran = map[string]bool{}
}

func (r *replayer) recordResult(ev replayLine) {
	if !slices.Contains(r.order, ev.CallID) {
		return // no matching tool_use; nothing to answer
	}
	if r.firstID == "" {
		r.firstID = ev.ID
	}
	r.results[ev.CallID] = providers.ContentBlock{
		Type: providers.BlockToolResult, ToolUseID: ev.CallID, Text: ev.Output, IsError: ev.Status != statusOK,
	}
}

// flushResults emits the tool results for the last assistant message, filling
// in "interrupted" (started) or "not_run" (never started) for calls that never
// logged one. Only the final flush (the last assistant message in the file)
// reports them in Interrupted: earlier orphans were already moved past by a
// later turn, so there is nothing to tell the user or log.
func (r *replayer) flushResults(final bool) {
	if len(r.order) == 0 {
		return
	}
	blocks := make([]providers.ContentBlock, len(r.order))
	for i, id := range r.order {
		b, ok := r.results[id]
		if !ok {
			status, out := statusInterrupted, interruptedOutput
			if !r.ran[id] {
				status, out = statusNotRun, notRunOutput
			}
			b = providers.ContentBlock{Type: providers.BlockToolResult, ToolUseID: id, Text: out, IsError: true}
			if final {
				r.st.Interrupted = append(r.st.Interrupted, InterruptedCall{ID: id, Tool: r.names[id], Status: status, Output: out})
			}
		}
		blocks[i] = b
	}
	for _, t := range r.injected {
		blocks = append(blocks, providers.ContentBlock{Type: providers.BlockText, Text: t})
	}
	r.st.Messages = append(r.st.Messages, providers.Message{Role: providers.RoleUser, Content: blocks})
	r.st.MessageIDs = append(r.st.MessageIDs, r.firstID)
	r.order, r.results, r.names, r.ran, r.firstID, r.injected = nil, nil, nil, nil, "", nil
}

// ResumeModel picks the model for a resumed session: the file's model when
// the file was last opened against the same base URL, else configured. notice
// is non-empty when the file's model was set aside.
func ResumeModel(st ReplayState, baseURL, configured string) (model, notice string) {
	if st.Model == "" || st.Model == configured {
		return configured, ""
	}
	if sameBaseURL(st.BaseURL, baseURL) {
		return st.Model, ""
	}
	return configured, fmt.Sprintf("session used model %s on another provider; continuing with %s", st.Model, configured)
}

func sameBaseURL(a, b string) bool {
	return a != "" && strings.TrimRight(a, "/") == strings.TrimRight(b, "/")
}

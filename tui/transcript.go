package tui

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/providers"
)

// transcriptDiffLines caps the diff rows a tool result prints.
const transcriptDiffLines = 30

// transcriptPreviewLines is how many output lines a shell/grep/ls row shows
// under the summary before "… +N lines".
const transcriptPreviewLines = 10

// Transcript turns streamed text and agent events into finished, styled
// blocks to print into scrollback. It is pure: no I/O, no Bubble Tea types.
type Transcript struct {
	ShowThinking bool
	Width        int
	// Skills maps each SKILL.md path to its skill name, so a read of one
	// shows as a skill row.
	Skills map[string]string

	text      mdStream
	reasoning mdStream
	thinking  bool
	thinkFrom time.Time
	calls     map[string]map[string]any // call_id -> args from tool_started
	running   []startedCall             // tools started and not yet settled, in order
	last      role                      // group of the last printed block
	marked    bool                      // the agent marker went out this turn
	lastTool  ToolOutput                // most recent tool_result / history tool
}

// role groups printed blocks. A blank line separates most group changes so
// user turns stay apart; agent text and tool rows sit tight with no blank,
// but consecutive tool blocks are separated so previews do not run together.
type role int

const (
	roleNone role = iota
	roleUser
	roleAgent
	roleTool
	roleNotice
)

const (
	agentMarker = "● "
	skillMarker = "◆ skill "
)

// startedCall is a tool shown as running in the live region until its result.
type startedCall struct{ id, tool string }

// ToolOutput is the most recent tool result the transcript rendered, for the
// Ctrl+O expand panel. Output is the TUI-facing text (already redacted).
type ToolOutput struct {
	Tool, Subject, Status, Output string
}

// User renders the user's prompt as a full-width background band; later
// lines are indented under the marker, which stays for copy/paste and
// terminals without colour.
func (t *Transcript) User(text string) []string {
	body := hang(strings.TrimRight(cleanText(text), "\n"), "› ", t.Width)
	return append(t.enter(roleUser), band(userStyle, t.Width).Render(body))
}

// band stretches a background style to the terminal width, when known.
func band(st lipgloss.Style, width int) lipgloss.Style {
	if width > 0 {
		return st.Width(width)
	}
	return st
}

// Text feeds assistant text. The first text after reasoning closes the
// thinking line, which is why it takes the current time.
func (t *Transcript) Text(delta string, now time.Time) []string {
	out := t.endThinking(now)
	for _, raw := range t.text.Feed(cleanText(delta)) {
		out = append(out, t.agentBlock(raw)...)
	}
	return out
}

// Reasoning feeds a reasoning delta; it is shown dim only with ShowThinking.
func (t *Transcript) Reasoning(delta string, now time.Time) []string {
	if !t.thinking {
		t.thinking, t.thinkFrom = true, now
	}
	if !t.ShowThinking {
		return nil
	}
	var out []string
	for _, raw := range t.reasoning.Feed(cleanText(delta)) {
		out = append(out, t.enter(roleAgent)...)
		out = append(out, perLine(dimStyle, raw))
	}
	return out
}

// Event handles agent events; only tool_started, tool_result and compaction
// print.
func (t *Transcript) Event(typ string, data map[string]any, now time.Time) []string {
	switch typ {
	case "tool_started":
		out := t.settle(now)
		id, _ := data["call_id"].(string)
		tool, _ := data["tool"].(string)
		args, _ := data["args"].(map[string]any)
		if t.calls == nil {
			t.calls = map[string]map[string]any{}
		}
		t.calls[id] = args
		t.running = append(t.running, startedCall{id: id, tool: tool})
		return out
	case "tool_result":
		out := t.settle(now)
		id, _ := data["call_id"].(string)
		tool, _ := data["tool"].(string)
		status, _ := data["status"].(string)
		output, _ := data["output"].(string)
		args := t.calls[id]
		delete(t.calls, id)
		t.running = slices.DeleteFunc(t.running, func(c startedCall) bool { return c.id == id })
		t.noteTool(tool, args, status, output)
		out = append(out, t.enter(roleTool)...)
		out = append(out, t.row(tool, args, status, output))
		out = append(out, outputPreview(tool, output, t.Width)...)
		if d := diffFromEvent(data); d != nil && status == "ok" {
			out = append(out, renderDiff(d, t.Width, transcriptDiffLines)...)
		}
		return out
	case "compaction":
		row := fmt.Sprintf("· compacted earlier messages (%s → %s tok)",
			formatTokens(intField(data, "tokens_before")), formatTokens(intField(data, "tokens_after")))
		out := append(t.settle(now), t.enter(roleNotice)...)
		return append(out, dimStyle.Render(row))
	case "task_started", "task_finished", "task_delivered":
		out := append(t.settle(now), t.enter(roleNotice)...)
		return append(out, dimStyle.Render(taskLine(typ, data)))
	}
	return nil
}

// TaskEvents renders a resumed session's replayed task events as the same
// lines a live run printed (design §153), one dim line each.
func (t *Transcript) TaskEvents(evs []core.TaskEvent) []string {
	if len(evs) == 0 {
		return nil // no task events: the reprint layout stays as it was
	}
	out := t.enter(roleNotice)
	for _, ev := range evs {
		if line := taskLine(ev.Type, taskEventData(ev)); line != "" {
			out = append(out, dimStyle.Render(line))
		}
	}
	return out
}

// taskEventData maps a replayed TaskEvent to the payload shape its live
// event carried.
func taskEventData(ev core.TaskEvent) map[string]any {
	data := map[string]any{"task_id": ev.ID, "kind": ev.Kind}
	switch ev.Type {
	case core.EvTaskStarted:
		data["label"], data["by"], data["log"] = ev.Label, ev.By, ev.Log
	case core.EvTaskFinished:
		data["state"], data["duration_ms"] = ev.State, ev.Duration
		if ev.ExitCode != nil {
			data["exit_code"] = *ev.ExitCode
		}
		if ev.Reason != "" {
			data["reason"] = ev.Reason
		}
	case core.EvTaskDelivered:
		data["via"] = ev.Via
	}
	return data
}

// History renders saved messages with the live chrome, for a resume. Tool
// results pair with their tool_use by id for the row's subject.
func (t *Transcript) History(msgs []providers.Message, redact func(string) string, now time.Time) []string {
	var out []string
	uses := map[string]providers.ContentBlock{}
	for _, msg := range msgs {
		if _, ok := core.IsSummary(msg); ok {
			out = append(out, t.Notice(dimStyle.Render("· compacted earlier messages"))...)
			continue
		}
		for _, b := range msg.Content {
			switch {
			case b.Type == providers.BlockToolUse:
				uses[b.ToolUseID] = b
			case b.Type == providers.BlockToolResult:
				out = append(out, t.historyTool(uses[b.ToolUseID], b, redact)...)
			case b.Type == providers.BlockText && msg.Role == providers.RoleUser:
				out = append(out, t.User(redact(b.Text))...)
			case b.Type == providers.BlockText:
				out = append(out, t.Text(redact(b.Text), now)...)
				out = append(out, t.settle(now)...)
			}
		}
	}
	return out
}

// historyTool renders a saved tool result as the final row of its call.
func (t *Transcript) historyTool(use, res providers.ContentBlock, redact func(string) string) []string {
	var args map[string]any
	_ = json.Unmarshal([]byte(redact(string(use.Input))), &args) // no args: the row has no subject
	status := "ok"
	if res.IsError {
		status = "error"
	}
	output := redact(res.Text)
	t.noteTool(use.Name, args, status, output)
	out := append(t.enter(roleTool), t.row(use.Name, args, status, output))
	return append(out, outputPreview(use.Name, output, t.Width)...)
}

// LastTool is the most recent tool result this transcript rendered.
func (t *Transcript) LastTool() ToolOutput { return t.lastTool }

func (t *Transcript) noteTool(tool string, args map[string]any, status, output string) {
	t.lastTool = ToolOutput{
		Tool: tool, Subject: subject(tool, args), Status: status, Output: output,
	}
}

// Notice prints jas-owned notice blocks as their own group.
func (t *Transcript) Notice(blocks ...string) []string {
	return append(t.enter(roleNotice), blocks...)
}

// Flush ends a run: it prints the partial block and any pending thinking
// line, and drops running rows whose result never came.
func (t *Transcript) Flush(now time.Time) []string {
	t.running = nil
	return t.settle(now)
}

// Live is the rendered partial block and the rows of tools still running, for
// the live region. Each has the gap and chrome it will have once printed, so
// nothing shifts when its final form lands in scrollback.
func (t *Transcript) Live() string {
	var parts []string
	if t.thinking && t.ShowThinking {
		if p := t.reasoning.Pending(); strings.TrimSpace(p) != "" {
			parts = append(parts, perLine(dimStyle, p))
		}
	}
	if p := t.text.Pending(); strings.TrimSpace(p) != "" {
		block := hang(renderBlock(p, t.contentWidth()), t.nextAgentPrefix(), t.Width)
		if len(parts) == 0 && t.paragraphGap() {
			block = "\n" + block
		}
		parts = append(parts, block)
	}
	// Match enter(roleAgent): blank when leaving user, notice or tool output;
	// agentBlock's paragraph gap is added above.
	if len(parts) > 0 && (t.last == roleUser || t.last == roleNotice || t.last == roleTool) {
		parts = append([]string{""}, parts...)
	}
	// Match enter(roleTool): no blank after agent text; blank after user/notice
	// or after a prior tool block (consecutive tools stay spaced in Live too).
	// pi puts Spacer(1) before every tool component; jas keeps agent↔tool tight
	// and only blanks between tool blocks (including concurrent running rows).
	if len(t.running) > 0 && len(parts) == 0 && (t.last == roleUser || t.last == roleNotice || t.last == roleTool) {
		parts = append(parts, "")
	}
	for i, c := range t.running {
		if i > 0 {
			parts = append(parts, "")
		}
		parts = append(parts, t.row(c.tool, t.calls[c.id], "running", ""))
	}
	return strings.Join(parts, "\n")
}

// enter switches the printed group to r, returning the blank separator line
// when the group changes after something was already printed. Agent text
// runs straight into its tool row (pi always Spacer(1) before each tool; jas
// does not), but tool output gets a blank before the agent text that follows
// it. Consecutive tool blocks get a blank so previews do not glue to the next
// ▸. A blank always precedes a new user turn (and other switches such as
// notices). Preview lines are not hang-indented (pi also leaves them flush;
// owner asked for no indent).
func (t *Transcript) enter(r role) []string {
	if t.last == r {
		if r == roleTool {
			return []string{""}
		}
		return nil
	}
	prev := t.last
	t.last, t.marked = r, false
	if prev == roleNone {
		return nil
	}
	if prev == roleAgent && r == roleTool {
		return nil
	}
	return []string{""}
}

// agentBlock renders a finished assistant block: the turn's first block gets
// the agent marker; later blocks hang under it, a blank apart like the
// paragraphs the model wrote.
func (t *Transcript) agentBlock(raw string) []string {
	var out []string
	if t.paragraphGap() {
		out = []string{""}
	}
	out = append(out, t.enter(roleAgent)...)
	prefix := t.nextAgentPrefix()
	t.marked = true
	return append(out, hang(renderBlock(raw, t.contentWidth()), prefix, t.Width))
}

// paragraphGap reports whether the next agent block follows an earlier block
// of the same reply, and so needs a blank before it.
func (t *Transcript) paragraphGap() bool { return t.last == roleAgent && t.marked }

func (t *Transcript) nextAgentPrefix() string {
	if t.last == roleAgent && t.marked {
		return hangIndent
	}
	return assistantStyle.Render(agentMarker)
}

// contentWidth is the width left for an agent block under its marker
// (0 = unknown, no limit).
func (t *Transcript) contentWidth() int { return max(t.Width-len(hangIndent), 0) }

// hang prefixes the first line of block with first and indents the rest,
// wrapping to width first so wrapped rows stay under the marker too.
func hang(block, first string, width int) string {
	if w := width - len(hangIndent); w > 0 {
		block = ansi.Wrap(block, w, "")
	}
	lines := strings.Split(block, "\n")
	for i := range lines {
		if i == 0 {
			lines[i] = first + lines[i]
		} else {
			lines[i] = hangIndent + lines[i]
		}
	}
	return strings.Join(lines, "\n")
}

// Settle prints what settle holds back, for output that must land after
// the model's text but before its next tool row (an approval diff).
func (t *Transcript) Settle(now time.Time) []string { return t.settle(now) }

// ToolGroup enters the tool group, returning its blank separator if any.
func (t *Transcript) ToolGroup() []string { return t.enter(roleTool) }

// settle closes thinking and prints the partial text block, preserving order
// before a tool row or at the end of a run.
func (t *Transcript) settle(now time.Time) []string {
	out := t.endThinking(now)
	if raw, ok := t.text.Flush(); ok {
		out = append(out, t.agentBlock(raw)...)
	}
	return out
}

func (t *Transcript) endThinking(now time.Time) []string {
	if !t.thinking {
		return nil
	}
	t.thinking = false
	out := t.enter(roleAgent)
	if raw, ok := t.reasoning.Flush(); ok && t.ShowThinking {
		out = append(out, perLine(dimStyle, raw))
	}
	secs := max(int(now.Sub(t.thinkFrom)/time.Second), 1)
	return append(out, dimStyle.Render(fmt.Sprintf("· thought for %ds", secs)))
}

// row renders a tool call, or a skill row when it reads a known SKILL.md.
func (t *Transcript) row(tool string, args map[string]any, status, output string) string {
	if name, ok := t.skillRead(tool, args); ok {
		out := "loaded"
		if status != "ok" {
			out = outcome(tool, status, output)
		}
		return statusRow(fmt.Sprintf("%s%s %s", skillMarker, core.Sanitize(name), out), status, t.Width)
	}
	return toolRow(tool, args, status, output, t.Width)
}

// skillRead returns the skill whose SKILL.md a read call loads.
func (t *Transcript) skillRead(tool string, args map[string]any) (string, bool) {
	p, _ := args["path"].(string)
	if tool != "read" || p == "" {
		return "", false
	}
	// Clean both sides: on Windows Clean also turns / into \, so a raw
	// key would never match.
	p = filepath.Clean(p)
	for loc, name := range t.Skills {
		if filepath.Clean(loc) == p {
			return name, true
		}
	}
	return "", false
}

// SkillUser renders a /skill invocation: the skill marker, then the prompt
// as typed, in one group.
func (t *Transcript) SkillUser(name, shown string) []string {
	out := append(t.enter(roleUser), dimStyle.Render(skillMarker+core.Sanitize(name)))
	return append(out, t.User(shown)...)
}

// toolRow renders "▸ <tool> <subject> <outcome>", cut to width with an
// ellipsis, on a band coloured by status.
func toolRow(tool string, args map[string]any, status, output string, width int) string {
	row := fmt.Sprintf("▸ %s %s %s", core.Sanitize(tool), subject(tool, args), outcome(tool, status, output))
	return statusRow(row, status, width)
}

// statusRow cuts row to width and puts it on a band coloured by status.
func statusRow(row, status string, width int) string {
	row = core.SanitizeLine(row) // its parts are sanitized; keep their spacing
	if width > 0 {
		row = ansi.Truncate(row, width, "…")
	}
	bg := toolOtherBg
	switch status {
	case "ok":
		bg = toolOkBg
	case "error", "denied", "cancelled":
		bg = toolErrBg
	}
	return band(toolStyle.Background(bg), width).Render(row)
}

func argString(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return core.SanitizeLine(s) // keep a command's own spacing
}

func subject(tool string, args map[string]any) string {
	switch tool {
	case "read", "write", "edit":
		return argString(args, "path")
	case "ls":
		if p := argString(args, "path"); p != "" {
			return p
		}
		return "."
	case "grep":
		return argString(args, "pattern")
	}
	if core.ShellTool(tool) {
		return argString(args, "command")
	}
	raw, _ := json.Marshal(args)
	return core.SummarizeCall(tool, raw)
}

// count is "(1 entry)" or "(n entries)".
func count(n int, one, many string) string {
	if n == 1 {
		return "(1 " + one + ")"
	}
	return fmt.Sprintf("(%d %s)", n, many)
}

func outcome(tool, status, output string) string {
	switch status {
	case "ok":
		n := outputLines(output)
		switch tool {
		case "read":
			return count(n, "line", "lines")
		case "ls":
			return count(n, "entry", "entries")
		case "grep":
			return count(n, "match", "matches")
		}
		return "ok"
	case "error":
		first, _, _ := strings.Cut(strings.TrimSpace(output), "\n")
		if first = core.Sanitize(first); first != "" {
			return "failed: " + first
		}
		return "failed"
	}
	return core.Sanitize(status)
}

// previewTools get a short output preview under their summary row.
func previewTools(tool string) bool {
	return core.ShellTool(tool) || tool == "grep" || tool == "ls"
}

// outputPreview renders up to transcriptPreviewLines of tool output for
// scrollback. read/write/edit skip it (read is noisy; write/edit use diffs).
func outputPreview(tool, output string, width int) []string {
	if !previewTools(tool) {
		return nil
	}
	output = strings.TrimRight(output, "\n")
	if output == "" || strings.HasPrefix(output, "[elided:") {
		return nil
	}
	lines := strings.Split(output, "\n")
	more := 0
	if len(lines) > transcriptPreviewLines {
		more = len(lines) - transcriptPreviewLines
		lines = lines[:transcriptPreviewLines]
	}
	out := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		line = core.Sanitize(line)
		if width > 0 {
			line = ansi.Truncate(line, width, "…")
		}
		out = append(out, dimStyle.Render(line))
	}
	if more > 0 {
		footer := fmt.Sprintf("… +%d lines", more)
		if width > 0 {
			footer = ansi.Truncate(footer, width, "…")
		}
		out = append(out, dimStyle.Render(footer))
	}
	return out
}

func outputLines(output string) int {
	output = strings.TrimRight(output, "\n")
	if output == "" {
		return 0
	}
	return strings.Count(output, "\n") + 1
}

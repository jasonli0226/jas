package tui

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"
	"github.com/jasonli0226/jas-agent/core"
)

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

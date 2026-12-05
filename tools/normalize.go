package tools

import (
	"regexp"
	"strconv"
	"strings"
)

// normalizeShell strips what shell output carries for a human but not for a
// model: ANSI color and cursor escapes, \r-overwritten progress lines and
// long runs of identical lines (issue #276). Only the copy sent to the model
// and logged is normalized; the TUI keeps the raw bytes.
func normalizeShell(out string) string {
	out = stripANSI(out)
	out = collapseCarriageReturns(out)
	out = collapseRepeatedLines(out)
	return out
}

// ansiPattern matches CSI escape sequences (color, cursor movement) and the
// few non-CSI ones commands print (OSC titles, charset selection).
var ansiPattern = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-_]`)

// stripANSI removes ANSI escape sequences.
func stripANSI(s string) string {
	return ansiPattern.ReplaceAllString(s, "")
}

// collapseCarriageReturns keeps only the final state of \r-overwritten
// progress lines: everything up to the last \r of each run. A \r ending the
// line is a CRLF line ending, not an overwrite, and is dropped.
func collapseCarriageReturns(s string) string {
	if !strings.Contains(s, "\r") {
		return s
	}
	var b strings.Builder
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if i := strings.LastIndexByte(line, '\r'); i >= 0 {
			line = line[i+1:]
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	out := b.String()
	return strings.TrimSuffix(out, "\n") // split added one back
}

// collapseRepeatedLines replaces runs of identical lines with the first line
// plus a count, so a streaming build log keeps one of its thousand lines.
func collapseRepeatedLines(s string) string {
	lines := strings.Split(s, "\n")
	var b strings.Builder
	for i := 0; i < len(lines); {
		j := i
		for j < len(lines) && lines[j] == lines[i] {
			j++
		}
		b.WriteString(lines[i])
		if n := j - i; n > 1 {
			b.WriteString("\n[repeated ")
			b.WriteString(strconv.Itoa(n - 1))
			if n-1 == 1 {
				b.WriteString(" more time]")
			} else {
				b.WriteString(" more times]")
			}
		}
		if j < len(lines) {
			b.WriteByte('\n')
		}
		i = j
	}
	return b.String()
}

// Package tools holds the built-in tools offered to the model.
package tools

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Truncate makes out valid UTF-8 and caps it at max bytes, keeping the head
// and the tail with a marker in between that counts the omitted lines — test
// runners and compilers print their summary at the end, so the tail is the
// part the agent usually needs. Both halves end at a newline when one exists.
// When head, marker and tail do not all fit (very small max), it keeps the
// head only, as before.
func Truncate(out []byte, max int) string {
	s := strings.ToValidUTF8(string(out), "�")
	if len(s) <= max {
		return s
	}
	head := cutAtNewline(cutUTF8(s, max*3/10), true) // 30% head
	if len(head) >= max {
		return keepHeadOnly(s, max)
	}
	// Reserve room for the marker even at its longest plausible count.
	tailLen := max - len(head) - len("\n[truncated: 9999999 more lines]")
	if tailLen <= 0 {
		return keepHeadOnly(s, max)
	}
	tail := cutAtNewline(cutUTF8Reverse(s, tailLen), false)
	if len(head)+len(tail) >= len(s) || // halves overlap
		len(head)+len(tail)+len(omitMarker(1)) > max { // marker would not fit
		return keepHeadOnly(s, max)
	}
	return head + omitMarker(strings.Count(s[len(head):len(s)-len(tail)], "\n")) + tail
}

// omitMarker counts the lines the middle omits.
func omitMarker(n int) string {
	return fmt.Sprintf("\n[truncated: %d more lines]", n)
}

// keepHeadOnly is the old head-only truncation: cut at the last newline
// before max (or at max when there is none) and append the marker.
func keepHeadOnly(s string, max int) string {
	cut := strings.LastIndexByte(s[:max], '\n')
	rest := 0
	if cut >= 0 {
		rest = cut + 1 // skip the newline we cut at
	} else {
		cut = max
		for cut > 0 && !utf8.RuneStart(s[cut]) {
			cut--
		}
		rest = cut
	}
	return fmt.Sprintf("%s%s", s[:cut], omitMarker(strings.Count(s[rest:], "\n")+1))
}

// cutUTF8 returns s[:n], backing up to a rune boundary when n lands mid-rune.
func cutUTF8(s string, n int) string {
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// cutUTF8Reverse returns the last n bytes of s, advanced forward to a rune
// boundary when the cut lands mid-rune.
func cutUTF8Reverse(s string, n int) string {
	if n >= len(s) {
		return s
	}
	start := len(s) - n
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

// cutAtNewline trims s back to just after the last newline (keep=true) or
// forward to just before the first (keep=false); without newlines it is
// returned unchanged.
func cutAtNewline(s string, keep bool) string {
	if keep {
		if i := strings.LastIndexByte(s, '\n'); i >= 0 {
			return s[:i+1]
		}
	} else if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[i:]
	}
	return s
}

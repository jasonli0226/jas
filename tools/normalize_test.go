package tools

import (
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

func TestNormalizeShell_ANSI(t *testing.T) {
	assert.Eq(t, normalizeShell("\x1b[31mred\x1b[0m plain"), "red plain")
}

func TestNormalizeShell_CarriageReturn(t *testing.T) {
	// A \r-overwritten progress bar collapses to its final state.
	assert.Eq(t, normalizeShell("10%\r50%\r100% done"), "100% done")
}

func TestNormalizeShell_CRLFKeepsLines(t *testing.T) {
	// A Windows line ending is not a progress overwrite.
	assert.Eq(t, normalizeShell("fix bug\r\nkey=x\r\n"), "fix bug\nkey=x\n")
	assert.Eq(t, normalizeShell("10%\r100%\r\n"), "100%\n")
}

func TestNormalizeShell_RepeatedLines(t *testing.T) {
	assert.Eq(t, normalizeShell("ok\nok\nok\nok"), "ok\n[repeated 3 more times]")
}

func TestNormalizeShell_PlainUnchanged(t *testing.T) {
	out := "line one\nline two\n  indented\nlast"
	assert.Eq(t, normalizeShell(out), out)
}

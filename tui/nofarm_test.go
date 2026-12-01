package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/internal/assert"
)

func TestCommands_NoFarm(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	c.submit("/farm")
	assert.Contains(t, c.printedText(), "unknown command /farm")
	assert.Eq(t, len(b.prov.Requests), 0)
	assert.Eq(t, c.m.running(), false)
}

func TestKeys_CtrlDigitIsPlainInput(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("draft")
	before, frame := c.printedText(), c.view()
	for _, mod := range []tea.KeyMod{tea.ModCtrl, tea.ModAlt} {
		for _, d := range "190" {
			c.update(tea.KeyPressMsg{Code: d, Mod: mod})
		}
	}
	assert.Eq(t, c.printedText(), before)
	assert.Eq(t, c.m.input.Value(), "draft")
	assert.Eq(t, c.view(), frame)
	if strings.Contains(c.m.hint, "farm") {
		t.Fatalf("hint mentions farm: %q", c.m.hint)
	}
}

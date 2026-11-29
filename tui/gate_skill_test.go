package tui

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
)

// skillDirs sets a temporary home and returns the demo skill folder of
// profiles a and b in it, with their /allowed display.
func skillDirs(t *testing.T) (a, b, shownA string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	a = filepath.Join(home, ".jas", "profiles", "a", "skills", "demo")
	b = filepath.Join(home, ".jas", "profiles", "b", "skills", "demo")
	return a, b, "skill: " + filepath.Join("~", ".jas", "profiles", "a", "skills", "demo")
}

var skillArgs = json.RawMessage(`{"path":"SKILL.md","content":"x"}`)

// grantSkill answers always to a call into dir and returns the notice.
func grantSkill(t *testing.T, g *Gate, msgs chan tea.Msg, dir string) string {
	t.Helper()
	res := allowAsync(context.Background(), g, core.AskAlwaysSkill(toolNamed(t, "write"), dir), skillArgs)
	nextApproval(t, msgs).reply <- "always"
	assert.Eq(t, (<-res).d, core.Granted)
	return (<-msgs).(noticeMsg).s
}

func TestGate_SkillAlwaysCoversFolder(t *testing.T) {
	a, _, shownA := skillDirs(t)
	g, msgs := newRecordingGate(core.Never)
	assert.Eq(t, grantSkill(t, g, msgs, a), "always: "+shownA+" (write/edit in this skill until jas quits)")
	for _, name := range []string{"write", "edit"} {
		d, err := g.Allow(context.Background(), core.AskAlwaysSkill(toolNamed(t, name), a), skillArgs, nil)
		assert.NoErr(t, err)
		assert.Eq(t, d, core.AutoGranted)
	}
	assert.Eq(t, len(msgs), 0) // no prompt for either
	other := filepath.Join(filepath.Dir(a), "other")
	res := allowAsync(context.Background(), g, core.AskAlwaysSkill(toolNamed(t, "write"), other), skillArgs)
	nextApproval(t, msgs).reply <- "n"
	assert.Eq(t, (<-res).d, core.Denied)
	eqStrings(t, g.Grants().List(), []string{shownA})
}

func TestGate_SkillGrantOtherProfileAsks(t *testing.T) {
	a, b, _ := skillDirs(t)
	g, msgs := newRecordingGate(core.Never)
	grantSkill(t, g, msgs, a)
	res := allowAsync(context.Background(), g, core.AskAlwaysSkill(toolNamed(t, "write"), b), skillArgs)
	nextApproval(t, msgs).reply <- "y"
	assert.Eq(t, (<-res).d, core.Granted)
}

func TestGate_SkillGrantQueuedCall(t *testing.T) {
	a, _, _ := skillDirs(t)
	g, msgs := newRecordingGate(core.Never)
	w := core.AskAlwaysSkill(toolNamed(t, "write"), a)
	first := allowAsync(context.Background(), g, w, skillArgs)
	ap := nextApproval(t, msgs)
	second := allowAsync(context.Background(), g, w, skillArgs)
	ap.reply <- "always"
	assert.Eq(t, (<-first).d, core.Granted)
	assert.Eq(t, (<-second).d, core.AutoGranted) // covered by the new grant: no second prompt
	<-msgs                                       // the always notice
	assert.Eq(t, len(msgs), 0)
}

func TestGate_WholeToolGrantMissesSkill(t *testing.T) {
	a, _, _ := skillDirs(t)
	g, msgs := newRecordingGate(core.AllMutating)
	_, ok := g.Grants().Add("write", skillArgs)
	assert.Eq(t, ok, true)
	res := allowAsync(context.Background(), g, core.AskAlwaysSkill(toolNamed(t, "write"), a), skillArgs)
	nextApproval(t, msgs).reply <- "y"
	assert.Eq(t, (<-res).d, core.Granted)
}

func TestGate_SkillNoticeSanitizedAndRedacted(t *testing.T) {
	_, _, _ = skillDirs(t)
	msgs := make(chan tea.Msg, 16)
	redact := func(s string) string { return strings.ReplaceAll(s, "sk-secret", "[REDACTED]") }
	g := NewGate(core.Never, false, redact, func(m tea.Msg) { msgs <- m })
	notice := grantSkill(t, g, msgs, "/x/skills/sk-secret\x1b[31m")
	if strings.Contains(notice, "sk-secret") || strings.Contains(notice, "\x1b") {
		t.Fatalf("notice = %q", notice)
	}
}

func TestGate_ResetClearsSkillGrant(t *testing.T) {
	a, _, _ := skillDirs(t)
	g, msgs := newRecordingGate(core.Never)
	grantSkill(t, g, msgs, a)
	g.Reset(core.Never)
	res := allowAsync(context.Background(), g, core.AskAlwaysSkill(toolNamed(t, "write"), a), skillArgs)
	nextApproval(t, msgs).reply <- "n"
	assert.Eq(t, (<-res).d, core.Denied)
}

package core_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
)

func TestMustAskShared(t *testing.T) {
	w := toolByName(t, "write")
	shared := core.AskAlwaysShared(w, "p")
	assert.Eq(t, core.MustAskShared(shared), "p")
	assert.Eq(t, core.MustAsk(shared), true)
	assert.Eq(t, core.MustAskShared(core.AskAlways(w)), "")
	assert.Eq(t, core.MustAskShared(w), "")
}

func TestSummarizeTool_SharedSuffix(t *testing.T) {
	w := toolByName(t, "write")
	args := json.RawMessage(`{"path":"a/SKILL.md"}`)
	assert.Eq(t, core.SummarizeTool(core.AskAlways(w), args), "a/SKILL.md")
	assert.Eq(t, core.SummarizeTool(core.AskAlwaysShared(w, "p"), args),
		"a/SKILL.md (in profile p's skills, shared with every profile that extends it)")
}

func TestMustAskSkill(t *testing.T) {
	w := toolByName(t, "write")
	s := core.AskAlwaysSkill(w, "/h/.jas/profiles/ds/skills/demo")
	assert.Eq(t, core.MustAsk(s), true)
	assert.Eq(t, core.Gated(core.Never, s), true)
	assert.Eq(t, core.MustAskSkill(s), "/h/.jas/profiles/ds/skills/demo")
	assert.Eq(t, core.MustAskShared(s), "")
	assert.Eq(t, core.MustAskSkill(core.AskAlways(w)), "")
	assert.Eq(t, core.MustAskSkill(core.AskAlwaysShared(w, "base")), "")
	assert.Eq(t, core.MustAskSkill(w), "")
	a := &core.Approver{Level: core.Never}
	d, err := a.Allow(context.Background(), s, json.RawMessage(`{}`), nil)
	assert.NoErr(t, err)
	assert.Eq(t, d, core.Unavailable) // jas run headless: still exit 5
}

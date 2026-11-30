package core

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
)

// projectTool is a mutating tool that may refuse a call or ask for it every time.
type projectTool struct {
	fakeTool
	refuse string
	always bool
}

func (p *projectTool) Refuse(json.RawMessage) string  { return p.refuse }
func (p *projectTool) AlwaysAsk(json.RawMessage) bool { return p.always }

func projectCall(name string) providers.ContentBlock {
	return providers.ContentBlock{Type: providers.BlockToolUse, ToolUseID: "1", Name: "project",
		Input: json.RawMessage(`{"name":"` + name + `"}`)}
}

func TestExecutor_RefuserBeforeGate(t *testing.T) {
	tool := &projectTool{fakeTool: fakeTool{name: "project", kind: Mutating}, refuse: "no"}
	gateCalled := false
	gate := gateFunc(func(Tool) (Decision, error) { gateCalled = true; return Granted, nil })
	log := &fakeLog{}
	res, err := newExec(log, gate, tool).Run(context.Background(), []providers.ContentBlock{projectCall("migrate")})
	assert.NoErr(t, err)
	assert.Eq(t, len(res), 1)
	assert.Eq(t, res[0].Text, "no")
	assert.Eq(t, res[0].IsError, true)
	assert.Eq(t, gateCalled, false)
	assert.Eq(t, tool.calls, 0)
	assert.Eq(t, statuses(log)[0], statusError)
}

func TestExecutor_AlwaysAskerNeverCoveredByGrant(t *testing.T) {
	grants := NewGrants(false)
	_, ok := grants.Add("project", json.RawMessage(`{"name":"migrate"}`))
	assert.Eq(t, ok, true)
	for _, always := range []bool{true, false} {
		tool := &projectTool{fakeTool: fakeTool{name: "project", kind: Mutating}, always: always}
		var mustAsk, prompted bool
		// A gate shaped like the chat's: a grant covers a call unless it must ask.
		gate := gateFunc(func(tl Tool) (Decision, error) {
			mustAsk = MustAsk(tl)
			if !mustAsk && grants.Covers(tl.Name(), json.RawMessage(`{"name":"migrate"}`)) {
				return AutoGranted, nil
			}
			prompted = true
			return Granted, nil
		})
		_, err := newExec(&fakeLog{}, gate, tool).Run(context.Background(), []providers.ContentBlock{projectCall("migrate")})
		assert.NoErr(t, err)
		assert.Eq(t, mustAsk, always)
		assert.Eq(t, prompted, always)
		assert.Eq(t, tool.calls, 1)
	}
}

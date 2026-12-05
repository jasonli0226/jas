package scenario

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/tools"
)

var testTools = map[string]Tool{
	"lint":    {Run: "make lint"},
	"build":   {Run: "go build ./...", Description: "Build every package"},
	"migrate": {Run: "make migrate", Approve: "always"},
}

func callTool(t *testing.T, tl core.Tool, p core.ExecPolicy, args string) core.Result {
	t.Helper()
	r, err := tl.Call(context.Background(), p, json.RawMessage(args))
	assert.NoErr(t, err)
	return r
}

func TestNewTool_NilWhenNoTools(t *testing.T) {
	assert.Eq(t, NewTool(nil, true) == nil, true)
	assert.Eq(t, NewTool(map[string]Tool{}, true) == nil, true)
}

func TestTool_Description(t *testing.T) {
	tl := NewTool(testTools, true)
	assert.Eq(t, tl.Name(), ToolName)
	assert.Eq(t, tl.Kind(), core.Mutating)
	d := tl.Description()
	b := strings.Index(d, "build — Build every package")
	l := strings.Index(d, "lint — make lint")
	m := strings.Index(d, "migrate — make migrate")
	if b < 0 || l < 0 || m < 0 || !(b < l && l < m) {
		t.Fatalf("description not sorted name — description lines:\n%s", d)
	}
	var schema struct {
		Required   []string
		Properties map[string]struct {
			Type string
			Enum []string
		}
	}
	assert.NoErr(t, json.Unmarshal(tl.Schema(), &schema))
	assert.Eq(t, strings.Join(schema.Required, ","), "name")
	assert.Eq(t, schema.Properties["name"].Type, "string")
	assert.Eq(t, strings.Join(schema.Properties["name"].Enum, ","), "build,lint,migrate")
}

func TestTool_UnknownName(t *testing.T) {
	tl := NewTool(map[string]Tool{"build": {Run: "true"}, "lint": {Run: "true"}}, true)
	r := callTool(t, tl, core.ExecPolicy{Root: t.TempDir()}, `{"name":"x"}`)
	assert.Eq(t, r.IsError, true)
	assert.Eq(t, r.Output, `unknown project tool "x"; available: build, lint`)
}

func TestTool_DefaultTimeout(t *testing.T) {
	var got time.Duration
	old := runCommand
	runCommand = func(_ context.Context, _ core.ExecPolicy, _ string, d time.Duration) (core.Result, error) {
		got = d
		return core.Result{}, nil
	}
	defer func() { runCommand = old }()
	callTool(t, NewTool(map[string]Tool{"build": {Run: "true"}}, true), core.ExecPolicy{Root: t.TempDir()}, `{"name":"build"}`)
	assert.Eq(t, got, DefaultTimeout)
}

func TestTool_DenyFloor(t *testing.T) {
	tl := NewTool(map[string]Tool{"leak": {Run: "cat .env"}}, true)
	r := callTool(t, tl, core.ExecPolicy{Root: t.TempDir()}, `{"name":"leak"}`)
	assert.Eq(t, r.IsError, true)
	assert.Eq(t, r.Denied, true)
	assert.Eq(t, r.Output, tools.BlockedMessage)
}

func TestTool_AlwaysAsk(t *testing.T) {
	tl := NewTool(testTools, true).(core.AlwaysAsker)
	assert.Eq(t, tl.AlwaysAsk(json.RawMessage(`{"name":"migrate"}`)), true)
	assert.Eq(t, tl.AlwaysAsk(json.RawMessage(`{"name":"build"}`)), false)
	assert.Eq(t, tl.AlwaysAsk(json.RawMessage(`{"name":"nope"}`)), false)
}

func TestTool_RefuseHeadless(t *testing.T) {
	headless := NewTool(testTools, false).(core.Refuser)
	assert.Eq(t, headless.Refuse(json.RawMessage(`{"name":"migrate"}`)),
		"project tool migrate needs approval every time and this run cannot ask; run it yourself or use the chat")
	assert.Eq(t, headless.Refuse(json.RawMessage(`{"name":"build"}`)), "")
	chat := NewTool(testTools, true).(core.Refuser)
	assert.Eq(t, chat.Refuse(json.RawMessage(`{"name":"migrate"}`)), "")
}

func TestTool_Command(t *testing.T) {
	tl := NewTool(testTools, true).(core.Commander)
	assert.Eq(t, tl.Command(json.RawMessage(`{"name":"build"}`)), "go build ./...")
	assert.Eq(t, tl.Command(json.RawMessage(`{"name":"nope"}`)), "")

	var out strings.Builder
	a := &core.Approver{Level: core.ShellOnly, Interactive: true, In: strings.NewReader("n\n"), Out: &out}
	_, err := a.Allow(context.Background(), NewTool(testTools, true), json.RawMessage(`{"name":"build"}`), nil)
	assert.NoErr(t, err)
	assert.Contains(t, out.String(), "approve project: build (go build ./...)?")
}

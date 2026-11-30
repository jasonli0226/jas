package scenario

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/tools"
)

// ToolName is the name the model calls the scenario's named tools by.
const ToolName = "project"

// runCommand runs a tool's command; tests replace it to see the timeout.
var runCommand = tools.RunCommand

// projectTool exposes a scenario's named tools to the model as one tool
// whose name argument picks the command. It is mutating: gated like shell.
type projectTool struct {
	tools  map[string]Tool
	names  []string // sorted
	canAsk bool     // false when this run cannot put a call to the user
}

var (
	_ core.AlwaysAsker = (*projectTool)(nil)
	_ core.Refuser     = (*projectTool)(nil)
	_ core.Commander   = (*projectTool)(nil)
)

// NewTool returns the project tool for the scenario's named tools, or nil
// when there are none. canAsk is false for a run that cannot put a call to
// the user (headless jas run, the farm planner); an approve: always tool is
// then refused before the gate. The chat and farm workers, which ask through
// their gates, pass true.
func NewTool(named map[string]Tool, canAsk bool) core.Tool {
	if len(named) == 0 {
		return nil
	}
	names := make([]string, 0, len(named))
	for n := range named {
		names = append(names, n)
	}
	sort.Strings(names)
	return &projectTool{tools: named, names: names, canAsk: canAsk}
}

func (*projectTool) Name() string    { return ToolName }
func (*projectTool) Kind() core.Kind { return core.Mutating }

func (p *projectTool) Description() string {
	var b strings.Builder
	b.WriteString("Run one of this project's named commands (from " + File + ") in the project root. " +
		"Returns combined stdout and stderr, and the exit status when non-zero. Tools:")
	for _, n := range p.names {
		t := p.tools[n]
		what := t.Description
		if what == "" {
			what = t.Run
		}
		b.WriteString("\n- " + n + " — " + what)
	}
	return b.String()
}

func (p *projectTool) Schema() json.RawMessage {
	enum, _ := json.Marshal(p.names)
	return json.RawMessage(`{"type":"object","properties":{` +
		`"name":{"type":"string","enum":` + string(enum) + `,"description":"The project tool to run."}},` +
		`"required":["name"]}`)
}

// lookup returns the named tool in args, if args parse and name one.
func (p *projectTool) lookup(args json.RawMessage) (string, Tool, bool) {
	var a struct {
		Name string `json:"name"`
	}
	if json.Unmarshal(args, &a) != nil {
		return "", Tool{}, false
	}
	t, ok := p.tools[a.Name]
	return a.Name, t, ok
}

// AlwaysAsk implements core.AlwaysAsker: an approve: always tool asks at
// every level and is never covered by a grant.
func (p *projectTool) AlwaysAsk(args json.RawMessage) bool {
	_, t, ok := p.lookup(args)
	return ok && t.Approve == approveAlways
}

// Command implements core.Commander: the command the named tool runs, shown
// in its approval prompt, or "" for an unknown name.
func (p *projectTool) Command(args json.RawMessage) string {
	_, t, _ := p.lookup(args)
	return t.Run
}

// Refuse implements core.Refuser: a run that cannot ask refuses an
// approve: always tool instead of stopping on it.
func (p *projectTool) Refuse(args json.RawMessage) string {
	if p.canAsk || !p.AlwaysAsk(args) {
		return ""
	}
	name, _, _ := p.lookup(args)
	return "project tool " + name + " needs approval every time and this run cannot ask; run it yourself or use the chat"
}

func (p *projectTool) Call(ctx context.Context, pol core.ExecPolicy, args json.RawMessage) (core.Result, error) {
	var a struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(args, &a); err != nil {
		return core.Result{Output: fmt.Sprintf("invalid arguments: %v", err), IsError: true}, nil
	}
	t, ok := p.tools[a.Name]
	if !ok {
		return core.Result{Output: fmt.Sprintf("unknown project tool %q; available: %s",
			core.Sanitize(a.Name), strings.Join(p.names, ", ")), IsError: true}, nil
	}
	if tools.BlockedCommand(pol, t.Run) {
		return core.Result{Output: tools.BlockedMessage, IsError: true}, nil
	}
	return runCommand(ctx, pol, t.Run, timeoutOr(t.Timeout, DefaultTimeout))
}

func timeoutOr(d, def time.Duration) time.Duration {
	if d > 0 {
		return d
	}
	return def
}

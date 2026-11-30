package farm

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/scenario"
	"github.com/jasonli0226/jas-agent/tools"
)

func TestWorkerPolicy_InheritsProtect(t *testing.T) {
	base := core.ExecPolicy{Root: "/main", Protect: []core.ProtectRule{{Glob: "package-lock.json", Regenerate: "npm install"}}}
	p := WorkerPolicy(base, Role{}, "/wt/a")
	assert.Eq(t, len(p.Protect), 1)
	assert.Eq(t, p.Protect[0].Glob, "package-lock.json")
}

// workerExec is the executor WorkerSession.Config builds for ws.
func workerExec(t *testing.T, ws WorkerSession) *core.Executor {
	t.Helper()
	log, err := core.OpenEventLog(filepath.Join(t.TempDir(), "events.jsonl"), nil, nil)
	assert.NoErr(t, err)
	t.Cleanup(func() { log.Close() })
	ws.Log = log
	return ws.Config(&fake.Provider{}, "m").Exec
}

func scWriteCall(path, content string) providers.ContentBlock {
	in, _ := json.Marshal(map[string]string{"path": path, "content": content})
	return providers.ContentBlock{Type: providers.BlockToolUse, ToolUseID: "1", Name: "write", Input: in}
}

func TestWorkerSession_PostWrite(t *testing.T) {
	root := t.TempDir()
	hookErr := errors.New("edit check failed")
	var ran []string
	ws := WorkerSession{
		Tools:  []core.Tool{tools.Write{}},
		Policy: WorkerPolicy(core.ExecPolicy{}, Role{Writes: []core.WriteRule{{All: []string{"**"}}}}, root),
		PostWrite: func(_ context.Context, _ core.ExecPolicy, resolved string) error {
			ran = append(ran, resolved)
			return hookErr
		},
	}
	x := workerExec(t, ws)
	if x.PostWrite == nil {
		t.Fatal("executor has no PostWrite hook")
	}
	res, err := x.Run(context.Background(), []providers.ContentBlock{scWriteCall("a.go", "x")})
	assert.NoErr(t, err)
	assert.Eq(t, len(ran), 1)
	assert.Eq(t, res[0].IsError, true) // the hook's failure rolls the write back
}

func TestWorkerSession_OwnedGeneratedFileRefused(t *testing.T) {
	root := t.TempDir()
	base := core.ExecPolicy{Protect: []core.ProtectRule{{Glob: "package-lock.json", Regenerate: "npm install"}}}
	ws := WorkerSession{
		Tools:  []core.Tool{tools.Write{}},
		Policy: WorkerPolicy(base, Role{Writes: []core.WriteRule{{All: []string{"package-lock.json"}}}}, root),
	}
	res, err := workerExec(t, ws).Run(context.Background(), []providers.ContentBlock{scWriteCall("package-lock.json", "{}")})
	assert.NoErr(t, err)
	assert.Eq(t, res[0].IsError, true)
	assert.Contains(t, res[0].Text, "npm install")
	if _, err := os.Stat(filepath.Join(root, "package-lock.json")); err == nil {
		t.Fatal("owned generated file was written")
	}
}

func TestSupervisor_ScenarioWiring(t *testing.T) {
	sc := map[string]scenario.Tool{"build": {Run: "true"}}
	s := &Supervisor{
		EditCheck:    []scenario.EditCheck{{Glob: "**/*.go", Run: "true"}},
		ScenarioTool: scenario.NewTool(sc, true),
	}
	shell := Role{Name: "coder", Tools: builtinTools()}
	ws := s.withScenario(WorkerSession{Role: shell, Policy: core.ExecPolicy{Root: t.TempDir()}})
	if ws.PostWrite == nil {
		t.Fatal("no PostWrite with edit checks")
	}
	if !hasTool(ws.Tools, scenario.ToolName) {
		t.Fatal("shell role lacks the project tool")
	}
	noShell := Role{Name: "docs", Tools: []string{"read", "write"}}
	ws = s.withScenario(WorkerSession{Role: noShell})
	if hasTool(ws.Tools, scenario.ToolName) {
		t.Fatal("a role without shell got the project tool")
	}
	none := (&Supervisor{}).withScenario(WorkerSession{Role: shell})
	if none.PostWrite != nil || len(none.Tools) != 0 {
		t.Fatal("no scenario must change nothing")
	}
}

func hasTool(ts []core.Tool, name string) bool {
	for _, t := range ts {
		if strings.EqualFold(t.Name(), name) {
			return true
		}
	}
	return false
}

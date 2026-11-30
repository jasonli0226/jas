package core

import (
	"context"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
)

func TestExecutor_ProtectRefusedBeforeGate(t *testing.T) {
	for _, name := range []string{"write", "edit"} {
		t.Run(name, func(t *testing.T) {
			root := protectRoot(t)
			log := &fakeLog{}
			gated := 0
			tl := &fakeTool{name: name, kind: Mutating}
			e := newExec(log, gateFunc(func(Tool) (Decision, error) { gated++; return Granted, nil }), tl)
			e.Policy = ExecPolicy{Root: root, Protect: migrations}
			rel := "prisma/migrations/2026_init/migration.sql"
			in := providers.ContentBlock{Type: providers.BlockToolUse, ToolUseID: "1", Name: name,
				Input: []byte(`{"path":"` + rel + `"}`)}
			res, err := e.Run(context.Background(), []providers.ContentBlock{in})
			assert.NoErr(t, err)
			assert.Eq(t, res[0].IsError, true)
			assert.Eq(t, res[0].Text, ProtectMessage(rel, migrations[0]))
			assert.Eq(t, gated, 0)
			assert.Eq(t, tl.calls, 0)
			assert.Eq(t, statuses(log)[0], "denied")
			n := 0
			for _, r := range log.snapshot() {
				if r.Typ == EvProtectDenied {
					n++
					assert.Eq(t, r.Data["path"], any(rel))
					assert.Eq(t, r.Data["rule"], any("prisma/migrations/**"))
					assert.Eq(t, r.Data["call_id"], any("1"))
					assert.Eq(t, r.Data["tool"], any(name))
				}
			}
			assert.Eq(t, n, 1)
		})
	}
}

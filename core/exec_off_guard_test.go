package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
)

// errMemoryOff is what the chat's memory-off guard refuses with.
var errMemoryOff = errors.New("memory is off in this session; turn memory on before writing notes")

// TestExec_MemoryOffGuardStillRefuses covers the chat's memory: off shape:
// the write guard is set (refusing writes into the profile memory outright)
// but the memory lift is gone from the policy. A note write must be refused
// by the precheck, not fall through to the approval gate's home prompt.
func TestExec_MemoryOffGuardStillRefuses(t *testing.T) {
	home := realpath(t, t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	memDir := filepath.Join(home, ".jas", "profiles", "ds", "memory")
	assert.NoErr(t, os.MkdirAll(memDir, 0o700))

	// the guard the chat publishes with memory off (memory.Guard's shape,
	// without importing memory: a func that refuses inside the dir)
	guard := func(tool, resolved string) error {
		if strings.HasPrefix(resolved, memDir+string(filepath.Separator)) {
			return errMemoryOff
		}
		return nil
	}
	e := newExec(&fakeLog{}, AllowAll{}, &fakeTool{name: "write", kind: Mutating})
	// no memory lift, but the home lift resolves the note path (memory off)
	e.Policy = ExecPolicy{Root: realpath(t, t.TempDir()), JasHome: filepath.Join(home, ".jas")}
	e.WritePrecheck = guard
	in, _ := json.Marshal(map[string]string{"path": "~/.jas/profiles/ds/memory/note.md"})
	c := call("1", "write")
	c.Input = in
	res, err := e.Run(context.Background(), []providers.ContentBlock{c})
	assert.NoErr(t, err) // the call refused with an error result, not a crash
	assert.Eq(t, res[0].IsError, true)
	assert.Contains(t, res[0].Text, "memory is off")
	w := &fakeTool{name: "write", kind: Mutating}
	if w.calls > 0 {
		t.Fatal("the refused write ran anyway")
	}
}

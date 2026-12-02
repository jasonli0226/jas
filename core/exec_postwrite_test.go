package core_test

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/tools"
)

// postWriteRun runs one call through an executor with the real file tools
// and hook as PostWrite; it returns the result block, the logged
// tool_result status and how often Touched was called.
func postWriteRun(t *testing.T, root, name, args string, hook func(context.Context, core.ExecPolicy, string) error) (providers.ContentBlock, string, int) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "e.jsonl")
	log, err := core.OpenEventLog(logPath, nil, nil)
	assert.NoErr(t, err)
	touched := 0
	ex := &core.Executor{
		Reg:    core.NewRegistry(append(tools.ReadOnly(), tools.Mutating()...)...),
		Policy: core.ExecPolicy{Root: root}, Gate: core.AllowAll{}, Log: log,
		Touched:   func(string, string) { touched++ },
		PostWrite: hook,
	}
	res, err := ex.Run(context.Background(), []providers.ContentBlock{{
		Type: providers.BlockToolUse, ToolUseID: "1", Name: name, Input: json.RawMessage(args),
	}})
	assert.NoErr(t, err)
	assert.NoErr(t, log.Close())
	return res[0], loggedStatus(t, logPath), touched
}

func loggedStatus(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	assert.NoErr(t, err)
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var ev struct{ Type, Status string }
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Type == core.EvToolResult {
			return ev.Status
		}
	}
	t.Fatal("no tool_result logged")
	return ""
}

func failHook(context.Context, core.ExecPolicy, string) error { return errors.New("lint: bad") }

func TestPostWrite_FailRestoresEdit(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	assert.NoErr(t, os.WriteFile(path, []byte("old"), 0o644))
	res, status, touched := postWriteRun(t, root, "edit", `{"path":"a.txt","old_string":"old","new_string":"new"}`, failHook)
	got, err := os.ReadFile(path)
	assert.NoErr(t, err)
	assert.Eq(t, string(got), "old")
	assert.Eq(t, res.IsError, true)
	assert.Eq(t, res.Text, "lint: bad")
	assert.Eq(t, status, "error")
	assert.Eq(t, touched, 0)
}

func TestPostWrite_FailRemovesNewFile(t *testing.T) {
	root := t.TempDir()
	res, _, _ := postWriteRun(t, root, "write", `{"path":"dir/new.txt","content":"x"}`, failHook)
	assert.Eq(t, res.IsError, true)
	_, err := os.Stat(filepath.Join(root, "dir", "new.txt"))
	assert.Eq(t, os.IsNotExist(err), true)
}

func TestPostWrite_KeepsModeOnRestore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod cannot set the exec bit; only the read-only bit is honored")
	}
	root := t.TempDir()
	path := filepath.Join(root, "run.sh")
	assert.NoErr(t, os.WriteFile(path, []byte("echo old\n"), 0o755))
	assert.NoErr(t, os.Chmod(path, 0o755)) // umask-proof
	postWriteRun(t, root, "write", `{"path":"run.sh","content":"echo new\n"}`, failHook)
	fi, err := os.Stat(path)
	assert.NoErr(t, err)
	assert.Eq(t, fi.Mode().Perm(), os.FileMode(0o755))
	got, _ := os.ReadFile(path)
	assert.Eq(t, string(got), "echo old\n")
}

func TestPostWrite_PassKeepsWrite(t *testing.T) {
	root := t.TempDir()
	var seen string
	hook := func(_ context.Context, p core.ExecPolicy, resolved string) error {
		seen = resolved
		assert.Eq(t, p.Root, root)
		return nil
	}
	res, status, touched := postWriteRun(t, root, "write", `{"path":"a.txt","content":"new"}`, hook)
	got, err := os.ReadFile(filepath.Join(root, "a.txt"))
	assert.NoErr(t, err)
	assert.Eq(t, string(got), "new")
	assert.Eq(t, res.IsError, false)
	assert.Eq(t, status, "ok")
	assert.Eq(t, touched, 1)
	want, _ := filepath.EvalSymlinks(filepath.Join(root, "a.txt"))
	gotPath, _ := filepath.EvalSymlinks(seen)
	assert.Eq(t, gotPath, want)
}

func TestPostWrite_NotCalledOnFailedWrite(t *testing.T) {
	root := t.TempDir()
	assert.NoErr(t, os.WriteFile(filepath.Join(root, "a.txt"), []byte("old"), 0o644))
	called := 0
	hook := func(context.Context, core.ExecPolicy, string) error { called++; return nil }
	res, status, _ := postWriteRun(t, root, "edit", `{"path":"a.txt","old_string":"missing","new_string":"x"}`, hook)
	assert.Eq(t, res.IsError, true)
	assert.Eq(t, status, "error")
	assert.Eq(t, called, 0)
}

// postWriteCancelled runs a write whose hook cancels the turn, then runs
// after(path) before failing; it returns the result block.
func postWriteCancelled(t *testing.T, root, args string, after func(string)) providers.ContentBlock {
	t.Helper()
	log, err := core.OpenEventLog(filepath.Join(t.TempDir(), "e.jsonl"), nil, nil)
	assert.NoErr(t, err)
	defer log.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	ex := &core.Executor{
		Reg:    core.NewRegistry(append(tools.ReadOnly(), tools.Mutating()...)...),
		Policy: core.ExecPolicy{Root: root}, Gate: core.AllowAll{}, Log: log,
		PostWrite: func(_ context.Context, _ core.ExecPolicy, resolved string) error {
			cancel()
			after(resolved)
			return errors.New("lint: cancelled")
		},
	}
	res, _ := ex.Run(ctx, []providers.ContentBlock{{
		Type: providers.BlockToolUse, ToolUseID: "1", Name: "write", Input: json.RawMessage(args),
	}})
	return res[0]
}

func TestPostWrite_CancelledStillRestores(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "a.txt")
	assert.NoErr(t, os.WriteFile(path, []byte("old"), 0o644))
	res := postWriteCancelled(t, root, `{"path":"a.txt","content":"new"}`, func(string) {})
	got, _ := os.ReadFile(path)
	assert.Eq(t, string(got), "old")
	assert.Eq(t, res.IsError, true)
	assert.Eq(t, res.Text, "cancelled")
}

func TestPostWrite_CancelledKeepsRollbackFailure(t *testing.T) {
	root := t.TempDir()
	// The hook deletes the new file, so removing it on rollback fails.
	res := postWriteCancelled(t, root, `{"path":"new.txt","content":"x"}`, func(p string) { _ = os.Remove(p) })
	assert.Eq(t, res.IsError, true)
	if !strings.HasPrefix(res.Text, "cancelled\nrollback failed: ") {
		t.Fatalf("output = %q, want cancelled with the rollback failure", res.Text)
	}
}

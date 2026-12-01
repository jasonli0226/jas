package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/internal/testutil"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/skills"
)

func TestMain_FarmAndAttachUnknown(t *testing.T) {
	for _, args := range [][]string{{"farm", "status"}, {"attach"}} {
		_, errOut, code := runJas(t, nil, args...)
		assert.Eq(t, code, core.ExitUsage)
		assert.Contains(t, errOut, `unknown command "`+args[0]+`"`)
	}
}

// A leftover .jas/farm.yaml is not read: it neither changes the trust bundle
// nor drops a project's recorded trust.
func TestTrust_FarmYAMLIgnored(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	assert.NoErr(t, os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("rules\n"), 0o644))
	never := func(string) bool { return false }
	before := currentTrustBundle(root, never)
	assert.NoErr(t, trustStore(home).Trust(root, before))
	assert.NoErr(t, os.MkdirAll(filepath.Join(root, ".jas"), 0o755))
	assert.NoErr(t, os.WriteFile(filepath.Join(root, ".jas", "farm.yaml"), []byte("check: make\n"), 0o644))
	assert.Eq(t, string(currentTrustBundle(root, never)), string(before))
	assert.Eq(t, loadCtx(t, root, home, false, false, "").trusted, true)
}

// The bundle layout of every remaining section is what older builds hashed,
// so trust recorded by them still holds.
func TestTrust_BundleStableWithoutFarm(t *testing.T) {
	b := trustBundle([]byte("rules\n"), []skills.Skill{{Location: "/r/.agents/skills/x/SKILL.md", Content: []byte("skill body")}},
		[]byte("check: go test ./...\n"), []projectFile{{name: ".jas/config.json", content: []byte(`{"approve":"never"}`)}})
	assert.Eq(t, core.ContentHash(b), "26e26057a0331914aa7277a1d63b82cdce89ef1bd8e51f8f1f48d1955f3274a3")
}

// Worktrees a removed farm left in the repo stay out of the file tools, so
// the agent never reads or edits a stale copy of the code.
func TestCLI_FileToolsDenyLeftoverWorktrees(t *testing.T) {
	dir := t.TempDir()
	wt := filepath.Join(dir, ".jas", "worktrees", "f1", "a")
	assert.NoErr(t, os.MkdirAll(wt, 0o700))
	assert.NoErr(t, os.WriteFile(filepath.Join(wt, "x.go"), []byte("package a"), 0o600))
	url, _ := testutil.FakeOpenAI(t, []fake.Turn{
		{Calls: []fake.Call{{Name: "read", Args: `{"path":".jas/worktrees/f1/a/x.go"}`}}},
		{Text: "done"},
	})
	env := []string{"JAS_MODEL=m", "JAS_BASE_URL=" + url, "JAS_API_KEY=test-key-0123456789", "GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir)}
	out, _, code := runJasIn(t, dir, env, "run", "--json", "task")
	assert.Eq(t, code, 0)
	var result string
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(l, `"type":"tool_result"`) {
			result = l
		}
	}
	assert.Contains(t, result, "denied")
}

// Records an older jas wrote for farm workers still list.
func TestSessions_ListsOldFarmWorkerRecord(t *testing.T) {
	dir := t.TempDir()
	recs := filepath.Join(dir, ".jas", "sessions")
	assert.NoErr(t, os.MkdirAll(recs, 0o700))
	old := `{"v":1,"session_id":"fw1","pid":1,"host":"x","state":"ended","mode":"farm-worker",` +
		`"farm":{"id":"f1","part":"a"},"heartbeat":"2099-01-01T00:00:00Z","started":"2099-01-01T00:00:00Z","touched":[]}`
	assert.NoErr(t, os.WriteFile(filepath.Join(recs, "fw1.json"), []byte(old), 0o600))
	env := []string{"GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir)}
	out, errOut, code := runJasIn(t, dir, env, "sessions")
	assert.Eq(t, code, 0)
	assert.Eq(t, errOut, "")
	assert.Contains(t, out, "fw1")
}

package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// The targets a `jas skill` command writes. They depend on the real home
// and project roots, so tests run the compiled binary (runJas) with its
// temp HOME rather than calling functions with injected paths.
func skillBody(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		t.Fatalf("read %s: %v", filepath.Join(dir, "SKILL.md"), err)
	}
	return string(data)
}

// Install writes ~/.agents/skills/jas-run (creating it), and also
// ~/.claude/skills/jas-run only when ~/.claude already exists.
func TestSkillCmd_InstallUser(t *testing.T) {
	home := skillHome(t)
	out, _, code := runJas(t, skillEnv(home), "skill", "install")
	assert.Eq(t, code, 0)
	assert.Contains(t, skillBody(t, filepath.Join(home, ".agents", "skills", "jas-run")), "name: jas-run")
	assert.Contains(t, out, filepath.Join(home, ".agents", "skills", "jas-run"))
	// no ~/.claude: not invented
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "jas-run")); !os.IsNotExist(err) {
		t.Fatalf("~/.claude/skills/jas-run should not exist: %v", err)
	}

	// with ~/.claude present, install covers it too
	assert.NoErr(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	out, _, code = runJas(t, skillEnv(home), "skill", "install")
	assert.Eq(t, code, 0)
	assert.Contains(t, skillBody(t, filepath.Join(home, ".claude", "skills", "jas-run")), "name: jas-run")
	assert.Contains(t, out, filepath.Join(home, ".claude", "skills", "jas-run"))
}

// A re-install of the same bytes is a no-op; a changed copy is replaced.
func TestSkillCmd_InstallIdempotentAndUpdates(t *testing.T) {
	home := skillHome(t)
	_, _, code := runJas(t, skillEnv(home), "skill", "install")
	assert.Eq(t, code, 0)
	dir := filepath.Join(home, ".agents", "skills", "jas-run")
	loc := filepath.Join(dir, "SKILL.md")
	before, err := os.Stat(loc)
	assert.NoErr(t, err)

	out, _, code := runJas(t, skillEnv(home), "skill", "install")
	assert.Eq(t, code, 0)
	after, err := os.Stat(loc)
	assert.NoErr(t, err)
	assert.Eq(t, after.ModTime(), before.ModTime()) // identical copy: no rewrite
	assert.NotContains(t, out, "updated")           // and no update claimed

	assert.NoErr(t, os.WriteFile(loc, []byte("---\nname: jas-run\ndescription: old\n---\nold\n"), 0o644))
	out, _, code = runJas(t, skillEnv(home), "skill", "install")
	assert.Eq(t, code, 0)
	assert.Contains(t, skillBody(t, dir), "Invoking `jas run`")
	assert.Contains(t, out, "installed\n")
}

// --project writes into the project root's .agents/skills (repo root), and
// .claude/skills only when .claude exists there.
func TestSkillCmd_InstallProject(t *testing.T) {
	home := skillHome(t)
	root := t.TempDir()
	assert.NoErr(t, os.MkdirAll(filepath.Join(root, ".claude"), 0o755))
	_, _, code := runJasIn(t, root, skillEnv(home), "skill", "install", "--project")
	assert.Eq(t, code, 0)
	assert.Contains(t, skillBody(t, filepath.Join(root, ".agents", "skills", "jas-run")), "name: jas-run")
	assert.Contains(t, skillBody(t, filepath.Join(root, ".claude", "skills", "jas-run")), "name: jas-run")

	// a project without .claude does not get one
	bare := t.TempDir()
	_, _, code = runJasIn(t, bare, skillEnv(home), "skill", "install", "--project")
	assert.Eq(t, code, 0)
	if _, err := os.Stat(filepath.Join(bare, ".claude", "skills", "jas-run")); !os.IsNotExist(err) {
		t.Fatalf("bare project grew a .claude/skills: %v", err)
	}
}

// --agent narrows the targets; an unknown agent name is a usage error.
func TestSkillCmd_AgentSelection(t *testing.T) {
	home := skillHome(t)
	assert.NoErr(t, os.MkdirAll(filepath.Join(home, ".claude"), 0o755))
	_, _, code := runJas(t, skillEnv(home), "skill", "install", "--agent", "agents")
	assert.Eq(t, code, 0)
	assert.Contains(t, skillBody(t, filepath.Join(home, ".agents", "skills", "jas-run")), "name: jas-run")
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "jas-run")); !os.IsNotExist(err) {
		t.Fatalf("--agent agents should not write ~/.claude/skills: %v", err)
	}
	_, _, code = runJas(t, skillEnv(home), "skill", "install", "--agent", "claude-code")
	assert.Eq(t, code, 0)
	assert.Contains(t, skillBody(t, filepath.Join(home, ".claude", "skills", "jas-run")), "name: jas-run")

	_, errOut, code := runJas(t, skillEnv(home), "skill", "install", "--agent", "warp")
	assert.Eq(t, code, 2)
	assert.Contains(t, errOut, `unknown agent "warp"`)
}

// Remove deletes only the jas-run directory; siblings survive; a missing
// copy is a note, not an error.
func TestSkillCmd_Remove(t *testing.T) {
	home := skillHome(t)
	_, _, code := runJas(t, skillEnv(home), "skill", "install")
	assert.Eq(t, code, 0)
	sibling := filepath.Join(home, ".agents", "skills", "keepme")
	assert.NoErr(t, os.MkdirAll(sibling, 0o755))
	assert.NoErr(t, os.WriteFile(filepath.Join(sibling, "SKILL.md"), []byte("---\nname: keepme\ndescription: d\n---\n"), 0o644))

	out, _, code := runJas(t, skillEnv(home), "skill", "remove")
	assert.Eq(t, code, 0)
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "jas-run")); !os.IsNotExist(err) {
		t.Fatalf("jas-run not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(sibling, "SKILL.md")); err != nil {
		t.Fatalf("sibling skill removed: %v", err)
	}
	assert.Contains(t, out, "removed")

	// removing when absent: note, exit 0
	out, _, code = runJas(t, skillEnv(home), "skill", "remove")
	assert.Eq(t, code, 0)
	assert.Contains(t, out, "not installed")
}

// List reports each target with current/stale/not installed, read-only.
func TestSkillCmd_List(t *testing.T) {
	home := skillHome(t)
	out, _, code := runJas(t, skillEnv(home), "skill", "list")
	assert.Eq(t, code, 0)
	assert.Contains(t, out, filepath.Join(home, ".agents", "skills"))
	assert.Contains(t, out, "not installed")

	_, _, code = runJas(t, skillEnv(home), "skill", "install", "--agent", "agents")
	assert.Eq(t, code, 0)
	out, _, code = runJas(t, skillEnv(home), "skill", "list")
	assert.Eq(t, code, 0)
	assert.Contains(t, out, "current")

	// stale: an edited copy is reported as stale, and list writes nothing
	assert.NoErr(t, os.WriteFile(filepath.Join(home, ".agents", "skills", "jas-run", "SKILL.md"), []byte("x"), 0o644))
	out, _, code = runJas(t, skillEnv(home), "skill", "list")
	assert.Eq(t, code, 0)
	assert.Contains(t, out, "stale")
}

// No subcommand or an unknown one is a usage error.
func TestSkillCmd_Usage(t *testing.T) {
	home := skillHome(t)
	for _, args := range [][]string{{"skill"}, {"skill", "sync"}, {"skill", "install", "--bogus"}} {
		_, errOut, code := runJas(t, skillEnv(home), args...)
		assert.Eq(t, code, 2)
		assert.Contains(t, errOut, "usage")
	}
}

// skillHome returns the HOME runJas gave the child process. The child's
// temp HOME is a second temp dir, not this test's; we cannot see it, so
// tests pass an explicit HOME through the environment and read it back
// here instead.
func skillHome(t *testing.T) string {
	t.Helper()
	return t.TempDir()
}

// skillEnv returns env overriding HOME (and USERPROFILE) to the same dir as
// the one skillHome returned, so the child writes where the test looks.
func skillEnv(home string) []string {
	return []string{"HOME=" + home, "USERPROFILE=" + home}
}

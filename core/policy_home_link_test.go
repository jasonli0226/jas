package core

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// TestResolve_ProfileHomeSymlinkedProfilesDir covers a profiles/ directory
// that is itself a symlink: the home lift must follow it, so a write into a
// profile still resolves instead of failing with "path outside project root".
func TestResolve_ProfileHomeSymlinkedProfilesDir(t *testing.T) {
	home := realpath(t, t.TempDir())
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	jas := filepath.Join(home, ".jas")
	// real profiles dir elsewhere; ~/.jas/profiles links to it
	real := filepath.Join(realpath(t, t.TempDir()), "profiles")
	assert.NoErr(t, os.MkdirAll(filepath.Join(real, "ds"), 0o755))
	assert.NoErr(t, os.WriteFile(filepath.Join(real, "ds", "AGENTS.md"), []byte("x"), 0o644))
	assert.NoErr(t, os.MkdirAll(jas, 0o700))
	assert.NoErr(t, os.Symlink(real, filepath.Join(jas, "profiles")))

	p := ExecPolicy{Root: realpath(t, t.TempDir()), JasHome: jas}
	got, err := p.Resolve("~/.jas/profiles/ds/AGENTS.md")
	assert.NoErr(t, err)
	assert.Eq(t, got, filepath.Join(real, "ds", "AGENTS.md"))
	if !p.InProfileHome(got) {
		t.Fatal("InProfileHome = false through the symlinked profiles dir")
	}
	// the floor still applies inside, and auth.json is never lifted
	for _, path := range []string{
		"~/.jas/profiles/ds/skills/.env",
		"~/.jas/auth.json",
	} {
		if _, err := p.Resolve(path); err == nil {
			t.Fatalf("Resolve(%q): expected refusal", path)
		}
	}
}

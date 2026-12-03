package tools

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// TestWrite_ProfileHomeDirMode covers a home-lifted mkdir: a profile
// directory the write tool creates must be 0700 (like jas profile new and
// createProfile), not the 0755 it uses inside the project.
func TestWrite_ProfileHomeDirMode(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	assert.NoErr(t, err)
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	jas := filepath.Join(home, ".jas")
	assert.NoErr(t, os.MkdirAll(jas, 0o700))
	p := policy(t)
	p.JasHome = jas
	r := call(t, Write{}, p, `{"path":"~/.jas/profiles/ds/AGENTS.md","content":"x"}`)
	assert.Eq(t, r.IsError, false)
	di, err := os.Stat(filepath.Join(jas, "profiles", "ds"))
	assert.NoErr(t, err)
	assert.Perm(t, di.Mode(), 0o700)
	// inside the project the mode stays 0755
	call(t, Write{}, p, `{"path":"d/e/f.txt","content":"x"}`)
	di, err = os.Stat(filepath.Join(p.Root, "d", "e"))
	assert.NoErr(t, err)
	assert.Perm(t, di.Mode(), 0o755)
}

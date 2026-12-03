package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/memory"
	"github.com/jasonli0226/jas-agent/settings"
)

// TestChat_MemoryOffRefusesProfileNote covers the interactive chat with
// memory: off: the guard must refuse a write into the profile's memory/
// outright, not leave it to the generic must-ask home prompt a user could
// approve — memory-off notes would sit unread until memory turns on again.
func TestChat_MemoryOffRefusesProfileNote(t *testing.T) {
	e := testEnv(t)
	e.interactive = true
	t.Setenv("JAS_MEMORY", "off")
	p := core.ExecPolicy{Root: e.root, JasHome: filepath.Join(e.home, ".jas")}
	assert.NoErr(t, os.MkdirAll(filepath.Join(e.home, ".jas"), 0o700))
	// the real path: loadMemory on a memory: off config still computes dirs
	_, m := loadMemory(p, e.home, settings.DefaultProfile, e.root,
		settings.Layers{}, os.Getenv, func(string) {})
	if m.mode != memory.ModeOff {
		t.Fatalf("mode = %v, want off", m.mode)
	}
	if m.dirs.Profile == "" {
		t.Fatal("memory: off lost the memory dirs; the guard cannot refuse")
	}
	b := &chatBackend{e: e}
	e.mem = m
	b.publishMemoryGuard()
	assert.NoErr(t, os.MkdirAll(m.dirs.Profile, 0o700))
	err := b.precheckMemoryWrite("write", filepath.Join(m.dirs.Profile, "note.md"))
	if err == nil {
		t.Fatal("memory: off let a profile note write through to the home prompt")
	}
	assert.Contains(t, err.Error(), "memory is off")
	// a write outside the memory dir is untouched (nil guard behavior)
	if err := b.precheckMemoryWrite("write", filepath.Join(e.root, "a.txt")); err != nil {
		t.Fatalf("memory: off refused a project write: %v", err)
	}
}

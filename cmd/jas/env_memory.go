package main

import (
	"cmp"
	"os"
	"path/filepath"
	"slices"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/memory"
	"github.com/jasonli0226/jas-agent/sessions"
	"github.com/jasonli0226/jas-agent/settings"
)

// memoryState is the session's memory: its dirs, the resolved setting and
// the two indexes loaded at start (or at the last /reload), their text
// already redacted. The zero value is off.
type memoryState struct {
	dirs             memory.Dirs
	mode             memory.Mode
	hideProject      bool
	profile, project memory.Index
}

// on reports whether the session has memory: a Memory section, the lift and
// the write guard.
func (m memoryState) on() bool {
	return m.mode != memory.ModeOff && m.dirs.Profile != ""
}

// memoryKey is the memory setting's name in settings.Keys.
const memoryKey = "memory"

// memorySetting is the owner's memory value (JAS_MEMORY, else the profile
// layer, else its parents nearest first, else global) and the project's
// (local, else project); "" is unset. The project value can only narrow the
// owner's (memory.ResolveMode).
func memorySetting(l settings.Layers, getenv func(string) string) (base, project string) {
	spec, _ := settings.LookupKey(memoryKey)
	owner := []string{getenv(spec.EnvName()), l.Profile.Values[memoryKey]}
	for _, p := range l.ProfileParents {
		owner = append(owner, p.File.Values[memoryKey])
	}
	owner = append(owner, l.Global.Values[memoryKey])
	return cmp.Or(owner...), cmp.Or(l.Local.Values[memoryKey], l.Project.Values[memoryKey])
}

// loadMemory resolves the memory setting for profile in root and loads both
// indexes, redacted. It returns p with the memory lift set and the memory
// dir appended to ReadRoots; with memory off the lift is cleared and
// ReadRoots left as given. Memory never fails a session: a
// project root it cannot key, or a lift the policy refuses, turns memory
// off with a warning, and an unreadable index loads empty with one.
func loadMemory(p core.ExecPolicy, home, profile, root string, layers settings.Layers,
	redact func(string) string, warn func(string)) (core.ExecPolicy, memoryState) {
	p.ProfileMemory = ""
	off := memoryState{mode: memory.ModeOff}
	mode, hide := memory.ResolveMode(memorySetting(layers, os.Getenv))
	if mode == memory.ModeOff {
		// keep the dirs (empty only when they cannot be computed): the
		// interactive chat refuses writes into the profile memory even
		// with memory off, so the home lift's must-ask prompt cannot be
		// approved into populating unread notes
		dirs, err := memoryDirs(home, profile, root)
		if err != nil {
			return p, off
		}
		return p, memoryState{dirs: dirs, mode: memory.ModeOff}
	}
	dirs, err := memoryDirs(home, profile, root)
	if err != nil {
		warn(err.Error() + "; memory is off for this session")
		return p, off
	}
	p.ProfileMemory = dirs.Profile
	if why := p.ProfileMemoryIgnored(); why != "" {
		warn(why)
		p.ProfileMemory = ""
		return p, off
	}
	if !p.ProfileMemoryLifted() {
		warn(unliftedMemory(dirs.Profile) + "; memory is off for this session")
		p.ProfileMemory = ""
		return p, off
	}
	m := memoryState{dirs: dirs, mode: mode, hideProject: hide}
	if m.profile, m.project, err = memory.LoadIndexes(dirs, hide); err != nil { // both come back empty
		warn(err.Error() + "; memory indexes not loaded")
	}
	for _, why := range []string{m.profile.Ignored, m.project.Ignored} {
		if why != "" {
			warn(why)
		}
	}
	m.profile.Text, m.project.Text = redact(m.profile.Text), redact(m.project.Text)
	p.ReadRoots = append(slices.Clip(p.ReadRoots), dirs.Profile)
	return p, m
}

// memoryDirs are profile's memory dirs for the project at root, keyed by
// its main checkout with symlinks resolved, so every spelling of the
// project path shares one project folder.
func memoryDirs(home, profile, root string) (memory.Dirs, error) {
	main := sessions.MainRoot(root)
	if r, err := filepath.EvalSymlinks(main); err == nil {
		main = r
	}
	return memory.DirsFor(settings.ProfileDir(home, profile), main)
}

// unliftedMemory says why the profile memory at dir gets no exception when
// the policy gives no reason (ProfileMemoryLifted false, Ignored "").
func unliftedMemory(dir string) string {
	return "profile memory " + dir + " is not a folder jas can use (a file, or missing behind a link)"
}

// newMemoryGuard is the write guard for m, or nil when memory is off.
// headless sessions (no one can approve a write) get memory read-only.
func newMemoryGuard(m memoryState, headless bool, redact func(string) string) *memory.Guard {
	if !m.on() {
		return nil
	}
	return &memory.Guard{Dirs: m.dirs, Mode: m.mode, Headless: headless, Redact: redact}
}

// guardMemory sets x's WritePrecheck and WriteGuard to newMemoryGuard's
// checks (both nil when memory is off).
func guardMemory(x *core.Executor, m memoryState, headless bool, redact func(string) string) {
	x.WritePrecheck, x.WriteGuard = nil, nil
	if g := newMemoryGuard(m, headless, redact); g != nil {
		x.WritePrecheck, x.WriteGuard = g.Precheck, g.Check
	}
}

// memoryMeta is the session_started / session_resumed memory object, or nil
// when memory is off. project_dir is "" when the project hides its memory.
func (m memoryState) meta() map[string]any {
	if !m.on() {
		return nil
	}
	project := m.dirs.Project
	if m.hideProject {
		project = ""
	}
	return map[string]any{
		"profile_dir": m.dirs.Profile, "project_dir": project,
		"index_bytes": len(m.profile.Text) + len(m.project.Text),
		"truncated":   m.profile.Truncated || m.project.Truncated,
	}
}

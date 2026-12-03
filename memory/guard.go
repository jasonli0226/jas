package memory

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Mode is the resolved memory setting for a run.
type Mode int

const (
	ModeOn Mode = iota
	ModeRead
	ModeOff
	// ModeOffRefused is ModeOff for a session that still knows its memory
	// dirs (the interactive chat, whose home lift could otherwise be
	// approved into): writes there are refused outright instead of falling
	// through to the generic must-ask home prompt.
	ModeOffRefused
)

// ParseMode parses a memory setting value: on, read or off.
func ParseMode(s string) (Mode, error) {
	switch s {
	case "on":
		return ModeOn, nil
	case "read":
		return ModeRead, nil
	case "off":
		return ModeOff, nil
	}
	return ModeOn, fmt.Errorf("memory: %q is not one of on, read, off", s)
}

// Refused reports a mode under which memory writes are refused outright:
// off-refused (see ModeOffRefused) only.
func (m Mode) Refused() bool { return m == ModeOffRefused }

// ResolveMode merges the base (global+profile) and project (project+local)
// settings; project "" means unset. A project value can only narrow a base
// that is on: it never turns a base off or read back on.
func ResolveMode(base, project string) (mode Mode, hideProject bool) {
	switch base {
	case "off":
		return ModeOff, false
	case "read":
		return ModeRead, false
	}
	switch project {
	case "read":
		return ModeRead, false
	case "off":
		return ModeRead, true
	}
	return ModeOn, false
}

// Guard holds the write rules for the memory folders.
type Guard struct {
	Dirs     Dirs
	Mode     Mode
	Headless bool
	Redact   func(string) string
}

// Holds reports whether resolved (absolute, symlinks resolved) lies in the
// profile memory dir. The dir is checked both raw and symlink-resolved so a
// path from a caller that did not resolve symlinks (a temp dir under macOS
// /var or a Windows 8.3 short name) still matches its own eval'd form.
func (g Guard) Holds(resolved string) bool {
	return Within(g.Dirs.Profile, resolved) || Within(EvalDir(g.Dirs.Profile), resolved)
}

// Precheck applies the write rules that need no content: a headless run or
// memory: read refuses every write, and a write must target a .md file
// directly in one of the two folders. It returns nil for paths outside the
// memory dir, and for ModeOff (callers skip memory then).
func (g Guard) Precheck(tool, resolved string) error {
	if g.Mode == ModeOff || !g.Holds(resolved) {
		return nil
	}
	if g.Mode.Refused() {
		return errors.New("memory is off in this session; turn memory on before writing notes")
	}
	if g.Headless {
		return errors.New("memory is read-only in this run: no one can approve the write")
	}
	if g.Mode == ModeRead {
		return errors.New("memory is read-only in this session (memory: read)")
	}
	profile, project := EvalDir(g.Dirs.Profile), EvalDir(g.Dirs.Project)
	if dir := filepath.Dir(resolved); dir != profile && dir != project {
		return fmt.Errorf("memory notes belong directly in %s or %s, not %s", g.Dirs.Profile, g.Dirs.Project, dir)
	}
	if name := filepath.Base(resolved); !strings.HasSuffix(name, ".md") && !IsIndex(name) {
		return fmt.Errorf("memory holds .md notes only, not %s", name)
	}
	return nil
}

// Check applies every write rule (Precheck's first) to a write or edit
// whose result is newContent. It returns nil where Precheck does.
func (g Guard) Check(tool, resolved string, existed bool, newContent string) error {
	if g.Mode == ModeOff || !g.Holds(resolved) {
		return nil
	}
	if err := g.Precheck(tool, resolved); err != nil {
		return err
	}
	name := filepath.Base(resolved)
	if IsIndex(name) {
		if tool == "write" && existed {
			return errors.New("change MEMORY.md with edit, not a whole-file write")
		}
	} else if err := ValidateNote(name, newContent); err != nil {
		return err
	}
	if g.Redact != nil && g.Redact(newContent) != newContent {
		return errors.New("memory notes cannot hold secrets; describe where the secret lives instead")
	}
	return nil
}

// IsIndex reports whether name is MEMORY.md in any case: on a
// case-insensitive file system every variant is the index, so none may be
// written as a note.
func IsIndex(name string) bool {
	return strings.EqualFold(name, indexFile)
}

// EvalDir resolves symlinks in the nearest existing ancestor of dir and
// re-appends the missing tail. On an unexpected error it returns dir as is.
func EvalDir(dir string) string {
	dir = filepath.Clean(dir)
	var tail []string
	for cur := dir; ; {
		if r, err := filepath.EvalSymlinks(cur); err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				r = filepath.Join(r, tail[i])
			}
			return r
		} else if !os.IsNotExist(err) {
			return dir
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return dir
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// Within reports whether path is root or lies under it (lexically).
func Within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode"
)

// envAssign matches a leading VAR=value word, which makes a command non-simple.
var envAssign = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)

// subcommand matches a second word that names a subcommand: not a flag, a
// path or a pattern.
var subcommand = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]*$`)

// riskyPrograms run or delete whatever their arguments name: shells,
// interpreters, wrappers that run another command, and destructive tools. A
// grant on any of them would cover arbitrary code, so they always ask. Names
// are compared lowercased, without a Windows extension or version suffix.
var riskyPrograms = map[string]bool{
	"sh": true, "bash": true, "zsh": true, "fish": true, "dash": true, "ksh": true, "csh": true,
	"tcsh": true, "ash": true, "busybox": true, "cmd": true, "powershell": true, "pwsh": true,
	"env": true, "sudo": true, "doas": true, "su": true, "runas": true, "xargs": true,
	"find": true, "rm": true, "rmdir": true, "del": true, "dd": true,
	"python": true, "py": true, "node": true, "deno": true, "bun": true, "bunx": true,
	"npx": true, "pnpx": true, "ruby": true, "perl": true, "php": true, "lua": true,
	"osascript": true, "eval": true, "exec": true, "command": true, "builtin": true,
	"nohup": true, "timeout": true, "nice": true, "time": true, "watch": true, "ssh": true,
}

// grantable reports whether the first two words of a command may key a
// grant: a program by bare name that is not risky, then a subcommand.
func grantable(words []string) bool {
	if len(words) < 2 || strings.ContainsAny(words[0], `/\`) || !subcommand.MatchString(words[1]) {
		return false
	}
	name := strings.ToLower(words[0])
	for _, ext := range []string{".exe", ".cmd", ".bat", ".com"} {
		name = strings.TrimSuffix(name, ext)
	}
	return !riskyPrograms[strings.TrimRight(name, "0123456789.")]
}

// Grants holds the approvals a user gave for the rest of a session: the shell
// commands that start with an approved pair of words, whole edit/write
// tools, and skill folders (writes and edits into one folder of the active
// profile's skills; see AddSkill). It is safe for concurrent use.
type Grants struct {
	windows bool

	mu    sync.RWMutex
	items map[string]string // internal key -> display grant
}

// NewGrants returns an empty set. With windows true, cmd.exe metacharacters
// (^ and %) also make a shell command non-simple.
func NewGrants(windows bool) *Grants {
	return &Grants{windows: windows, items: map[string]string{}}
}

// shellKey returns the internal key and display text for a shell call: its
// first two words. ok is false for anything that is not a simple, parseable
// command whose first two words are grantable.
func (g *Grants) shellKey(args json.RawMessage) (key, display string, ok bool) {
	var a struct{ Command string }
	if _, dup := duplicateKey(args); dup || json.Unmarshal(args, &a) != nil {
		return "", "", false
	}
	if !g.simple(a.Command) {
		return "", "", false
	}
	// The key words are the raw tokens, never unquoted ones: cmd.exe does not
	// treat \ ' or " as quoting, so g\o must not pass for go.
	words := strings.FieldsFunc(a.Command, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(words) == 0 || envAssign.MatchString(words[0]) {
		return "", "", false
	}
	if _, wok := ShellWords(a.Command); !wok || !grantable(words) {
		return "", "", false
	}
	words = words[:2]
	for _, w := range words {
		if strings.ContainsAny(w, `\'"`) {
			return "", "", false
		}
	}
	// NUL cannot appear in a shell command, so it keeps ["a b","c"] and
	// ["a","b c"] apart where the display text would not.
	return "shell\x00" + strings.Join(words, "\x00"), "shell: " + strings.Join(words, " "), true
}

// projectKey returns the internal key and display text for a call to the
// scenario's project tool: one grant per named tool. ok is false for
// ambiguous or unparseable arguments, or a missing or unprintable name.
func projectKey(args json.RawMessage) (key, display string, ok bool) {
	var a struct{ Name string }
	if _, dup := duplicateKey(args); dup || json.Unmarshal(args, &a) != nil {
		return "", "", false
	}
	if a.Name == "" || strings.ContainsFunc(a.Name, unicode.IsControl) {
		return "", "", false
	}
	return projectKeyPrefix + a.Name, "project: " + Sanitize(a.Name), true
}

// simple reports whether the raw command text is free of operators that could
// chain, redirect or substitute another command, and of control characters:
// a NUL inside a word would forge the key of two words.
func (g *Grants) simple(cmd string) bool {
	bad := ";&|`><\n\r"
	if g.windows {
		bad += "^%"
	}
	return !strings.ContainsAny(cmd, bad) && !strings.Contains(cmd, "$(") &&
		!strings.ContainsFunc(cmd, unicode.IsControl)
}

// Covers reports whether a granted approval already allows this call.
func (g *Grants) Covers(tool string, args json.RawMessage) bool {
	key, _, ok := g.grantKey(tool, args)
	if !ok {
		return false
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	_, ok = g.items[key]
	return ok
}

// Add records a grant for this call and returns its display text. ok is false
// when the call can't be granted: a non-simple or unparseable shell command,
// a project call without a name, or a tool other than shell, project, edit
// or write.
func (g *Grants) Add(tool string, args json.RawMessage) (grant string, ok bool) {
	key, grant, ok := g.grantKey(tool, args)
	if !ok {
		return "", false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.items[key] = grant
	return grant, true
}

// CanAdd reports whether Add would record a grant for this call, without
// recording one: the approval prompt offers always only then (#320).
func (g *Grants) CanAdd(tool string, args json.RawMessage) bool {
	_, _, ok := g.grantKey(tool, args)
	return ok
}

// grantKey is the internal key and display text of the grant this call
// would get; ok is false when it can't get one.
func (g *Grants) grantKey(tool string, args json.RawMessage) (key, grant string, ok bool) {
	if ShellTool(tool) {
		tool = "shell" // task_shell shares shell's grants
	}
	switch tool {
	case "edit", "write":
		if _, dup := duplicateKey(args); dup {
			return "", "", false
		}
		return tool, tool, true
	case "shell":
		return g.shellKey(args)
	case "project":
		return projectKey(args)
	}
	return "", "", false
}

// skillKeyPrefix starts the internal key of a skill folder grant; NUL keeps
// it apart from tool names and shell keys.
const skillKeyPrefix = "skill\x00"

// AddSkill records a grant for writes and edits into the skill folder dir (a
// resolved path) and returns its display text: the folder, with the home
// directory shortened to ~, sanitized.
func (g *Grants) AddSkill(dir string) (grant string) {
	shown := dir
	if home, err := os.UserHomeDir(); err == nil && home != "" && within(home, dir) {
		if rel, err := filepath.Rel(home, dir); err == nil {
			shown = filepath.Join("~", rel)
		}
	}
	grant = "skill: " + Sanitize(shown)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.items[skillKeyPrefix+dir] = grant
	return grant
}

// CoversSkill reports whether a grant covers the skill folder dir. It is
// exact equality on the resolved path, with no case folding or other
// normalisation: a mismatch only asks again.
func (g *Grants) CoversSkill(dir string) bool {
	g.mu.RLock()
	defer g.mu.RUnlock()
	_, ok := g.items[skillKeyPrefix+dir]
	return ok
}

// List returns the display text of every grant, sorted.
func (g *Grants) List() []string {
	g.mu.RLock()
	defer g.mu.RUnlock()
	out := make([]string, 0, len(g.items))
	for _, d := range g.items {
		out = append(out, d)
	}
	sort.Strings(out)
	return out
}

// Remove drops the grant with this display text and reports whether one existed.
func (g *Grants) Remove(grant string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	found := false
	for k, d := range g.items {
		if d == grant {
			delete(g.items, k)
			found = true
		}
	}
	return found
}

// projectKeyPrefix starts the internal key of a project tool grant.
const projectKeyPrefix = "project\x00"

// DropProject removes every project tool grant whose tool name keep
// rejects and returns their display text, sorted. A grant names a tool, not
// its command, so a reloaded scenario that changes or removes a tool's run
// must drop its grant.
func (g *Grants) DropProject(keep func(name string) bool) []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	var dropped []string
	for k, d := range g.items {
		name, ok := strings.CutPrefix(k, projectKeyPrefix)
		if ok && !keep(name) {
			delete(g.items, k)
			dropped = append(dropped, d)
		}
	}
	sort.Strings(dropped)
	return dropped
}

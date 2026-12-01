// Package scenario reads a repo's .jas/scenario.yaml: what the repo is, the
// command that says the work is good, protected paths and named tools.
package scenario

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/jasonli0226/jas-agent/core"
	"go.yaml.in/yaml/v3"
)

// File is the scenario's path relative to the repo root.
const File = ".jas/scenario.yaml"

// Types is the v1 set of repo types.
var Types = []string{"web", "server", "cli", "library", "ml", "infra", "other"}

const (
	// DefaultTimeout bounds a tool and the end-of-run check.
	DefaultTimeout = 10 * time.Minute
	// DefaultEditCheckTimeout bounds one edit_check command.
	DefaultEditCheckTimeout = 30 * time.Second

	approveAlways = "always"
)

var toolName = regexp.MustCompile(`^[a-z0-9_-]+$`)

// EditCheck is a fast per-file check run after a write or edit to a path
// matching Glob; {file} in Run is the edited path.
type EditCheck struct {
	Glob string `yaml:"glob"`
	Run  string `yaml:"run"`
}

// Generated is a file a tool writes as a side effect.
type Generated struct {
	Path       string `yaml:"path"`
	Regenerate string `yaml:"regenerate"`
}

// Tool is a named project command the model can run.
type Tool struct {
	Run         string        `yaml:"run"`
	Description string        `yaml:"description"`
	Approve     string        `yaml:"approve"` // "" or "always"
	Timeout     time.Duration `yaml:"-"`       // 0 = DefaultTimeout
}

// Scenario is a parsed .jas/scenario.yaml. Every field is optional.
type Scenario struct {
	Types     []string
	Stacks    []string
	Check     string
	EditCheck []EditCheck
	Protect   []string
	Generated []Generated
	Tools     map[string]Tool
	Hash      string // core.ContentHash of the file bytes; set by Load
}

type fileTool struct {
	Tool    `yaml:",inline"`
	Timeout string `yaml:"timeout"`
}

type fileScenario struct {
	Types     []string            `yaml:"types"`
	Stacks    []string            `yaml:"stacks"`
	Check     string              `yaml:"check"`
	EditCheck []EditCheck         `yaml:"edit_check"`
	Protect   []string            `yaml:"protect"`
	Generated []Generated         `yaml:"generated"`
	Tools     map[string]fileTool `yaml:"tools"`
}

func errf(format string, a ...any) error {
	return fmt.Errorf("%s: %s", File, fmt.Sprintf(format, a...))
}

// Parse decodes b strictly (unknown keys are an error) and validates it.
func Parse(b []byte) (Scenario, error) {
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	var f fileScenario
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return Scenario{}, errf("%v", err)
	}
	s := Scenario{
		Types: f.Types, Stacks: f.Stacks, Check: f.Check,
		EditCheck: f.EditCheck, Protect: f.Protect, Generated: f.Generated,
	}
	if len(f.Tools) > 0 {
		s.Tools = make(map[string]Tool, len(f.Tools))
	}
	for name, ft := range f.Tools {
		t := ft.Tool
		if ft.Timeout != "" {
			d, err := time.ParseDuration(ft.Timeout)
			if err != nil || d <= 0 {
				return Scenario{}, errf("tools.%s.timeout: %q is not a positive duration such as 30s or 2h", name, ft.Timeout)
			}
			t.Timeout = d
		}
		s.Tools[name] = t
	}
	s.normalize()
	if err := s.Validate(); err != nil {
		return Scenario{}, err
	}
	return s, nil
}

// Validate reports the first problem, naming the file and key.
func (s Scenario) Validate() error {
	for _, t := range s.Types {
		if !slices.Contains(Types, t) {
			return errf("types: unknown type %q (one of %s)", t, strings.Join(Types, ", "))
		}
	}
	if s.Check != "" && strings.TrimSpace(s.Check) == "" {
		return errf("check: must not be blank")
	}
	for i, e := range s.EditCheck {
		if strings.TrimSpace(e.Run) == "" {
			return errf("edit_check[%d].run: must not be empty", i)
		}
		if !doublestar.ValidatePattern(e.Glob) {
			return errf("edit_check[%d].glob: %q is not a valid glob", i, e.Glob)
		}
	}
	if err := s.validateProtect(); err != nil {
		return err
	}
	if err := s.validateGenerated(); err != nil {
		return err
	}
	return s.validateTools()
}

func (s Scenario) validateProtect() error {
	seen := map[string]bool{}
	for i, p := range s.Protect {
		switch {
		case blankPath(p):
			return errf("protect[%d]: must name a path or glob inside the repo (a directory is \"dir/**\")", i)
		case !doublestar.ValidatePattern(p):
			return errf("protect[%d]: %q is not a valid glob", i, p)
		case escapes(p):
			return errf("protect[%d]: %q must stay inside the repo root", i, p)
		case seen[cleanPath(p)]:
			return errf("protect[%d]: %q is listed twice", i, p)
		}
		seen[cleanPath(p)] = true
	}
	return nil
}

// validateGenerated checks the generated list: paths inside the repo, each
// listed once, each with a regenerate command.
func (s Scenario) validateGenerated() error {
	seen := map[string]bool{}
	for i, g := range s.Generated {
		switch {
		case blankPath(g.Path) || escapes(g.Path):
			return errf("generated[%d].path: %q must be a path inside the repo root", i, g.Path)
		case seen[cleanPath(g.Path)]:
			return errf("generated[%d].path: %q is listed twice", i, g.Path)
		case strings.TrimSpace(g.Regenerate) == "":
			return errf("generated[%d].regenerate: must not be empty", i)
		}
		seen[cleanPath(g.Path)] = true
	}
	return nil
}

// normalize puts protect globs, edit_check globs and generated paths in
// clean slash form ("./dist/**" -> "dist/**", "build/" -> "build"), the
// form a root-relative path is matched against. Blank entries stay as they
// are for Validate to reject.
func (s *Scenario) normalize() {
	for i, p := range s.Protect {
		s.Protect[i] = cleanPath(p)
	}
	for i, e := range s.EditCheck {
		if e.Glob != "" {
			s.EditCheck[i].Glob = cleanPath(e.Glob)
		}
	}
	for i, g := range s.Generated {
		s.Generated[i].Path = cleanPath(g.Path)
	}
}

// cleanPath is p in clean slash form; a blank p is returned unchanged.
func cleanPath(p string) string {
	if strings.TrimSpace(p) == "" {
		return p
	}
	return path.Clean(filepath.ToSlash(p))
}

// blankPath reports whether p names nothing, or only the repo root.
func blankPath(p string) bool {
	return strings.TrimSpace(p) == "" || cleanPath(p) == "."
}

func (s Scenario) validateTools() error {
	for _, name := range s.toolNames() {
		t := s.Tools[name]
		if !toolName.MatchString(name) {
			return errf("tools.%s: name must match [a-z0-9_-]+", name)
		}
		if strings.TrimSpace(t.Run) == "" {
			return errf("tools.%s.run: must not be empty", name)
		}
		if t.Approve != "" && t.Approve != approveAlways {
			return errf("tools.%s.approve: %q is not allowed (only %q)", name, t.Approve, approveAlways)
		}
	}
	return nil
}

// escapes reports whether p is absolute (on any OS) or has a ".." element.
func escapes(p string) bool {
	if filepath.IsAbs(p) || strings.HasPrefix(p, "/") || strings.HasPrefix(p, `\`) ||
		(len(p) > 1 && p[1] == ':') {
		return true
	}
	return slices.Contains(strings.Split(path.Clean(filepath.ToSlash(p)), "/"), "..")
}

func (s Scenario) toolNames() []string {
	names := make([]string, 0, len(s.Tools))
	for n := range s.Tools {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Load reads root's scenario file. It returns nil, nil, nil when the file is
// absent; the raw bytes are for the trust bundle.
func Load(root string) (*Scenario, []byte, error) {
	b, err := os.ReadFile(filepath.Join(root, File))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, errf("%v", err)
	}
	s, err := Parse(b)
	if err != nil {
		return nil, nil, err
	}
	s.Hash = core.ContentHash(b)
	return &s, b, nil
}

// Summary is the system-prompt orientation line, built only from the file;
// "" when there is nothing to say.
func (s Scenario) Summary() string {
	var parts []string
	repo := strings.Join(s.Types, ", ")
	switch {
	case repo != "" && len(s.Stacks) > 0:
		repo += " (" + strings.Join(s.Stacks, ", ") + ")"
	case repo == "":
		repo = strings.Join(s.Stacks, ", ")
	}
	if repo != "" {
		parts = append(parts, "Repo: "+repo+".")
	}
	if len(s.Protect) > 0 {
		parts = append(parts, "Protected: "+strings.Join(s.Protect, ", ")+".")
	}
	if s.Check != "" {
		parts = append(parts, "Check: "+s.Check+".")
	}
	return strings.Join(parts, " ")
}

// Commands lists every command the file runs: check, each edit_check run in
// file order, each generated regenerate command in file order, each tool run
// sorted by tool name. A write refused on a generated path tells the agent
// to run its regenerate command, so the trust prompt lists them.
func (s Scenario) Commands() []string {
	var out []string
	if s.Check != "" {
		out = append(out, s.Check)
	}
	for _, e := range s.EditCheck {
		out = append(out, e.Run)
	}
	for _, g := range s.Generated {
		out = append(out, g.Regenerate)
	}
	for _, n := range s.toolNames() {
		out = append(out, s.Tools[n].Run)
	}
	return out
}

// Always reports whether the named tool exists and prompts at every level.
func (s Scenario) Always(name string) bool {
	t, ok := s.Tools[name]
	return ok && t.Approve == approveAlways
}

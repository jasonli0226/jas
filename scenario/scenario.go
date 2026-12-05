// Package scenario reads a repo's .jas/scenario.yaml: what the repo is, the
// command that says the work is good, protected paths and named tools.
package scenario

import (
	"bytes"
	"errors"
	"fmt"
	"go.yaml.in/yaml/v3"
	"io"
	"regexp"
	"time"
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

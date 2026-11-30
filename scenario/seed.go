package scenario

import (
	"path/filepath"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
)

// Seed is what a new project inherits from an existing repo's setup.
type Seed struct {
	Scenario    Scenario // types, stacks, check, edit_check, protect, tools
	Conventions string   // the AGENTS.md text to carry over, if any
	Source      string   // absolute path of the repo it came from
}

// LoadSeed reads repoRoot's scenario and context file. Either may be absent.
func LoadSeed(repoRoot string) (Seed, error) {
	abs, err := filepath.Abs(repoRoot)
	if err != nil {
		return Seed{}, err
	}
	seed := Seed{Source: abs}
	s, _, err := Load(abs)
	if err != nil {
		return Seed{}, err
	}
	if s != nil {
		seed.Scenario = *s
	}
	if _, content, ok := core.FindContextFile(abs); ok {
		seed.Conventions = strings.TrimSpace(string(content))
	}
	return seed, nil
}

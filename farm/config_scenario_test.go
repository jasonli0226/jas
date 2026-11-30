package farm

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/scenario"
)

func countContaining(ss []string, sub string) int {
	n := 0
	for _, s := range ss {
		if strings.Contains(s, sub) {
			n++
		}
	}
	return n
}

func TestLoadConfig_ScenarioLayer(t *testing.T) {
	checkNotice := ".jas/farm.yaml check overrides .jas/scenario.yaml check; move it to the scenario"
	tests := []struct {
		name            string
		global, project string
		sc              *scenario.Scenario
		check           func(t *testing.T, cfg Config, notices []string)
	}{
		{
			name: "scenario check beats global", global: "check: g\n",
			sc: &scenario.Scenario{Check: "s"},
			check: func(t *testing.T, cfg Config, notices []string) {
				assert.Eq(t, cfg.Check, "s")
				assert.Eq(t, cfg.Vars["check"].Source, SourceScenario)
				assert.Eq(t, cfg.PartCheck, "s") // part_check unset -> check
				assert.Eq(t, countContaining(notices, "overrides"), 0)
			},
		},
		{
			name: "project check overrides scenario", project: "check: p\n",
			sc: &scenario.Scenario{Check: "s"},
			check: func(t *testing.T, cfg Config, notices []string) {
				assert.Eq(t, cfg.Check, "p")
				assert.Eq(t, cfg.Vars["check"].Source, SourceProject)
				assert.Eq(t, cfg.Vars["check"].Overrides, SourceScenario)
				assert.Eq(t, countContaining(notices, checkNotice), 1)
				assert.Eq(t, countContaining(notices, "overrides"), 1)
			},
		},
		{
			name: "scenario build tool", sc: &scenario.Scenario{Tools: map[string]scenario.Tool{"build": {Run: "s"}}},
			check: func(t *testing.T, cfg Config, _ []string) {
				assert.Eq(t, reflect.DeepEqual(cfg.Vars["build"], Var{Value: []string{"s"}, Source: SourceScenario}), true)
			},
		},
		{
			name: "project lint var overrides scenario lint tool", project: "vars:\n  lint: p\n",
			sc: &scenario.Scenario{Tools: map[string]scenario.Tool{"lint": {Run: "s"}}},
			check: func(t *testing.T, cfg Config, notices []string) {
				assert.Eq(t, cfg.Vars["lint"].Value[0], "p")
				assert.Eq(t, cfg.Vars["lint"].Source, SourceProject)
				assert.Eq(t, countContaining(notices, ".jas/farm.yaml vars.lint overrides .jas/scenario.yaml tools.lint; move it to the scenario"), 1)
				assert.Eq(t, countContaining(notices, "overrides"), 1)
			},
		},
		{
			name: "scenario generated beats global []", global: "generated: []\n",
			sc: &scenario.Scenario{Generated: []scenario.Generated{{Path: "a", Regenerate: "b"}}},
			check: func(t *testing.T, cfg Config, _ []string) {
				assert.Eq(t, reflect.DeepEqual(cfg.Generated, []Generated{{Path: "a", Regenerate: "b"}}), true)
				assert.Eq(t, cfg.generatedSet, true)
			},
		},
		{
			name: "scenario generated [] turns detection off",
			sc:   &scenario.Scenario{Generated: []scenario.Generated{}},
			check: func(t *testing.T, cfg Config, _ []string) {
				assert.Eq(t, len(cfg.Generated), 0)
				assert.Eq(t, cfg.generatedSet, true)
			},
		},
		{
			name: "project generated [] overrides scenario", project: "generated: []\n",
			sc: &scenario.Scenario{Generated: []scenario.Generated{{Path: "a", Regenerate: "b"}}},
			check: func(t *testing.T, cfg Config, notices []string) {
				assert.Eq(t, len(cfg.Generated), 0)
				assert.Eq(t, cfg.generatedSet, true)
				assert.Eq(t, countContaining(notices, ".jas/farm.yaml generated overrides .jas/scenario.yaml generated; move it to the scenario"), 1)
			},
		},
		{
			name: "no scenario: detection as today",
			check: func(t *testing.T, cfg Config, notices []string) {
				assert.Eq(t, cfg.Check, "go build ./... && go test ./...") // Detect from go.mod
				assert.Eq(t, cfg.Vars["check"].Source, SourceDetected)
				assert.Eq(t, cfg.generatedSet, false)
				assert.Eq(t, len(notices), 0)
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			root, home := t.TempDir(), t.TempDir()
			write(t, filepath.Join(root, "go.mod"), "module x\n")
			if tc.global != "" {
				write(t, filepath.Join(home, "farm.yaml"), tc.global)
			}
			if tc.project != "" {
				write(t, filepath.Join(root, ".jas", "farm.yaml"), tc.project)
			}
			cfg, notices, err := LoadConfig(root, home, true, tc.sc)
			assert.NoErr(t, err)
			tc.check(t, cfg, notices)
		})
	}
}

func TestLoadConfig_ScenarioPartCheckStillWins(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	write(t, filepath.Join(home, "farm.yaml"), "part_check: \"\"\n")
	cfg, _, err := LoadConfig(root, home, true, &scenario.Scenario{Check: "s"})
	assert.NoErr(t, err)
	assert.Eq(t, cfg.Check, "s")
	assert.Eq(t, cfg.PartCheck, "")
}

// A generated list the scenario accepts never fails the farm's own check.
func TestLoadConfig_ScenarioGeneratedNormalized(t *testing.T) {
	sc, err := scenario.Parse([]byte("generated: [{path: ./package-lock.json, regenerate: y}]"))
	if err != nil {
		t.Fatal(err)
	}
	cfg, _, err := LoadConfig(t.TempDir(), t.TempDir(), false, &sc)
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	assert.Eq(t, cfg.Generated[0].Path, "package-lock.json")
}

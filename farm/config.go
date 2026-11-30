// Package farm splits one task into parts run in parallel worktrees.
package farm

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"time"

	"github.com/jasonli0226/jas-agent/scenario"
	"github.com/jasonli0226/jas-agent/tools"
	"go.yaml.in/yaml/v3"
)

// Source values for Var.Source.
const (
	SourceProject  = "project"
	SourceScenario = "scenario"
	SourceUser     = "user"
	SourceDetected = "detected"
	SourceUnset    = "unset"
)

const (
	onFailureDrop  = "drop"
	onFailureAbort = "abort"

	// warnMaxWorkers is the worker count above which a notice is raised.
	warnMaxWorkers = 4

	farmFile = "farm.yaml"

	// Config.ReviewFrom values.
	reviewFromConfig = "config"
	reviewFromFlag   = "flag"

	// ReviewFromFlag is Config.ReviewFrom when --review set the review.
	ReviewFromFlag = reviewFromFlag
)

// Var is one resolved variable.
type Var struct {
	Value  []string
	Source string // project | scenario | user | detected | unset
	// Overrides is SourceScenario when the project farm.yaml set a value
	// the scenario also sets; "" otherwise.
	Overrides string `json:",omitempty"` // omitted: ConfigDigest stays as before without a scenario
}

// scenarioVars are the farm variables the scenario sets, each with its
// project farm.yaml and scenario key names for the override notice.
var scenarioVars = []struct{ name, projKey, scKey string }{
	{"check", "check", "check"},
	{"build", "vars.build", "tools.build"},
	{"lint", "vars.lint", "tools.lint"},
}

// BuiltinVars are the fixed variable names every config knows.
var BuiltinVars = []string{"check", "test_globs", "src_globs", "build", "lint"}

// Split bounds how a task is divided.
type Split struct {
	MaxWorkers    int
	MinParts      int
	DisjointFiles bool
}

// Worktree controls where and how part worktrees are made.
type Worktree struct {
	Dir   string
	Copy  []string
	Setup string
}

// Budget caps tokens, time and request rate.
type Budget struct {
	PerWorkerTokens   int
	FarmTokens        int
	MaxOutputTokens   int
	IntegratorReserve float64
	PerWorkerTimeout  time.Duration
	FarmTimeout       time.Duration
	RequestsPerMinute int
	// ApprovalWait holds an unattended farm's gated calls this long even
	// with no attached client (--approval-wait overrides it); 0 holds them
	// only while a client is attached.
	ApprovalWait time.Duration
}

// BoardCfg bounds the shared board.
type BoardCfg struct {
	MaxRounds    int
	PostChars    int
	DeliverChars int
}

// Models names optional per-stage model overrides.
type Models struct {
	Planner    string
	Integrator string
	Reviewer   string
}

// RoleDef is the raw role definition from config; whole-role replacement
// across layers.
type RoleDef struct {
	Tools   []string `yaml:"tools"`
	Writes  []string `yaml:"writes"`
	Prompt  string   `yaml:"prompt"`
	Approve string   `yaml:"approve"`
	Model   string   `yaml:"model"`
	Budget  int      `yaml:"budget"`
}

// Config is the merged farm configuration.
type Config struct {
	Check     string
	PartCheck string // run on each part before it is done; "" = off; unset in files = Check
	Vars      map[string]Var
	Split     Split
	Worktree  Worktree
	Budget    Budget
	// CachedTokenWeight is the host's cached_token_weight (not a farm.yaml
	// key): every farm pool charges cached prompt tokens at it.
	CachedTokenWeight float64
	Board             BoardCfg
	OnFailure         string // drop | abort
	Models            Models
	Roles             map[string]RoleDef
	Generated         []Generated // see ResolveGenerated; unset = detected defaults
	// Review runs the read-only reviewer after integration; ReviewFrom says
	// who asked: "" (off), "config" or "flag".
	Review     bool
	ReviewFrom string

	partCheckSet bool // some layer set part_check (possibly to "")
	generatedSet bool // some layer set generated (possibly to [])
}

// fileCfg mirrors farm.yaml; pointers distinguish "unset" from zero.
type fileCfg struct {
	Check     string               `yaml:"check"`
	PartCheck *string              `yaml:"part_check"`
	Vars      map[string]yaml.Node `yaml:"vars"`
	Split     struct {
		MaxWorkers    *int  `yaml:"max_workers"`
		MinParts      *int  `yaml:"min_parts"`
		DisjointFiles *bool `yaml:"disjoint_files"`
	} `yaml:"split"`
	Worktree struct {
		Dir   *string   `yaml:"dir"`
		Copy  *[]string `yaml:"copy"`
		Setup *string   `yaml:"setup"`
	} `yaml:"worktree"`
	Budget struct {
		PerWorkerTokens   *int     `yaml:"per_worker_tokens"`
		FarmTokens        *int     `yaml:"farm_tokens"`
		MaxOutputTokens   *int     `yaml:"max_output_tokens"`
		IntegratorReserve *float64 `yaml:"integrator_reserve"`
		PerWorkerTimeout  *string  `yaml:"per_worker_timeout"`
		FarmTimeout       *string  `yaml:"farm_timeout"`
		RequestsPerMinute *int     `yaml:"requests_per_minute"`
		ApprovalWait      *string  `yaml:"approval_wait"`
	} `yaml:"budget"`
	Board struct {
		MaxRounds    *int `yaml:"max_rounds"`
		PostChars    *int `yaml:"post_chars"`
		DeliverChars *int `yaml:"deliver_chars"`
	} `yaml:"board"`
	OnFailure *string `yaml:"on_failure"`
	Review    *bool   `yaml:"review"`
	Models    struct {
		Planner    *string `yaml:"planner"`
		Integrator *string `yaml:"integrator"`
		Reviewer   *string `yaml:"reviewer"`
	} `yaml:"models"`
	Roles     map[string]RoleDef `yaml:"roles"`
	Generated *[]Generated       `yaml:"generated"`
}

func defaults() Config {
	return Config{
		Split:     Split{MaxWorkers: 3, MinParts: 2, DisjointFiles: true},
		Budget:    Budget{PerWorkerTokens: 1500000, FarmTokens: 5000000, MaxOutputTokens: 16000, IntegratorReserve: 0.2, PerWorkerTimeout: 30 * time.Minute, FarmTimeout: 2 * time.Hour},
		Board:     BoardCfg{MaxRounds: 3, PostChars: 500, DeliverChars: 2000},
		OnFailure: onFailureDrop,
		Roles:     map[string]RoleDef{},
	}
}

// LoadConfig layers built-in defaults, <home>/farm.yaml, the trusted
// scenario sc (nil: none) and (when trusted) <root>/.jas/farm.yaml, merged
// key by key. The scenario sets check, generated and the build and lint
// variables (from its tools); a project farm.yaml value for one of them wins
// with a notice. Notices are non-fatal messages.
func LoadConfig(root, home string, projectTrusted bool, sc *scenario.Scenario) (Config, []string, error) {
	cfg := defaults()
	var notices []string
	userVars := map[string][]string{}
	projVars := map[string][]string{}

	userPath := filepath.Join(home, farmFile)
	projPath := filepath.Join(root, ".jas", farmFile)

	if _, err := loadLayer(userPath, &cfg, userVars); err != nil {
		return Config{}, nil, err
	}
	scVars := applyScenario(&cfg, sc)
	if projectTrusted {
		f, err := loadLayer(projPath, &cfg, projVars)
		if err != nil {
			return Config{}, nil, err
		}
		if sc != nil && sc.Generated != nil && f.Generated != nil {
			notices = append(notices, overrideNotice("generated", "generated"))
		}
	} else if _, err := os.Stat(projPath); err == nil {
		notices = append(notices, "ignoring untrusted project .jas/farm.yaml")
	}

	cfg.Vars = resolveVars(root, userVars, scVars, projVars)
	for _, v := range scenarioVars {
		if cfg.Vars[v.name].Overrides != "" {
			notices = append(notices, overrideNotice(v.projKey, v.scKey))
		}
	}
	if v := cfg.Vars["check"]; len(v.Value) > 0 {
		cfg.Check = v.Value[0]
	}
	if !cfg.partCheckSet {
		cfg.PartCheck = cfg.Check
	}
	if err := validate(cfg); err != nil {
		return Config{}, nil, err
	}
	if cfg.Split.MaxWorkers > warnMaxWorkers {
		notices = append(notices, fmt.Sprintf("split.max_workers %d is >%d; success falls as agents are added", cfg.Split.MaxWorkers, warnMaxWorkers))
	}
	return cfg, notices, nil
}

// overrideNotice says the project farm.yaml's projKey hides the scenario's
// scKey.
func overrideNotice(projKey, scKey string) string {
	return fmt.Sprintf(".jas/farm.yaml %s overrides %s %s; move it to the scenario", projKey, scenario.File, scKey)
}

// applyScenario applies sc's generated list onto cfg (a set list, even [],
// replaces the global one) and returns the variables it sets; nil sc sets
// nothing.
func applyScenario(cfg *Config, sc *scenario.Scenario) map[string][]string {
	vars := map[string][]string{}
	if sc == nil {
		return vars
	}
	if sc.Generated != nil {
		gen := make([]Generated, len(sc.Generated))
		for i, g := range sc.Generated {
			gen[i] = Generated{Path: g.Path, Regenerate: g.Regenerate}
		}
		cfg.Generated, cfg.generatedSet = gen, true
	}
	if sc.Check != "" {
		vars["check"] = []string{sc.Check}
	}
	for _, name := range []string{"build", "lint"} {
		if t, ok := sc.Tools[name]; ok && t.Run != "" {
			vars[name] = []string{t.Run}
		}
	}
	return vars
}

// loadLayer reads one file (missing is fine) and applies it onto cfg. It
// returns the file as decoded (zero when missing).
func loadLayer(path string, cfg *Config, vars map[string][]string) (fileCfg, error) {
	var f fileCfg
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return f, nil
	}
	if err != nil {
		return f, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil && !errors.Is(err, io.EOF) {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	if err := apply(cfg, f, vars); err != nil {
		return f, fmt.Errorf("%s: %w", path, err)
	}
	return f, nil
}

func set[T any](dst *T, src *T) {
	if src != nil {
		*dst = *src
	}
}

func apply(cfg *Config, f fileCfg, vars map[string][]string) error {
	for name, n := range f.Vars {
		vals, err := nodeStrings(n)
		if err != nil {
			return fmt.Errorf("vars.%s: %w", name, err)
		}
		vars[name] = vals
	}
	if f.Check != "" {
		vars["check"] = []string{f.Check}
	}
	if f.PartCheck != nil {
		cfg.PartCheck, cfg.partCheckSet = *f.PartCheck, true
	}
	if f.Generated != nil {
		cfg.Generated, cfg.generatedSet = *f.Generated, true
	}
	set(&cfg.Split.MaxWorkers, f.Split.MaxWorkers)
	set(&cfg.Split.MinParts, f.Split.MinParts)
	set(&cfg.Split.DisjointFiles, f.Split.DisjointFiles)
	set(&cfg.Worktree.Dir, f.Worktree.Dir)
	set(&cfg.Worktree.Copy, f.Worktree.Copy)
	set(&cfg.Worktree.Setup, f.Worktree.Setup)
	set(&cfg.Budget.PerWorkerTokens, f.Budget.PerWorkerTokens)
	set(&cfg.Budget.FarmTokens, f.Budget.FarmTokens)
	set(&cfg.Budget.MaxOutputTokens, f.Budget.MaxOutputTokens)
	set(&cfg.Budget.IntegratorReserve, f.Budget.IntegratorReserve)
	set(&cfg.Budget.RequestsPerMinute, f.Budget.RequestsPerMinute)
	for _, d := range []struct {
		name string
		src  *string
		dst  *time.Duration
	}{
		{"per_worker_timeout", f.Budget.PerWorkerTimeout, &cfg.Budget.PerWorkerTimeout},
		{"farm_timeout", f.Budget.FarmTimeout, &cfg.Budget.FarmTimeout},
		{"approval_wait", f.Budget.ApprovalWait, &cfg.Budget.ApprovalWait},
	} {
		if d.src == nil {
			continue
		}
		v, err := time.ParseDuration(*d.src)
		if err != nil {
			return fmt.Errorf("budget.%s: %w", d.name, err)
		}
		if v < 0 && d.name == "approval_wait" { // a negative hold would wait the default window
			return fmt.Errorf("budget.%s: %s is negative", d.name, *d.src)
		}
		*d.dst = v
	}
	set(&cfg.Board.MaxRounds, f.Board.MaxRounds)
	set(&cfg.Board.PostChars, f.Board.PostChars)
	set(&cfg.Board.DeliverChars, f.Board.DeliverChars)
	set(&cfg.OnFailure, f.OnFailure)
	set(&cfg.Models.Planner, f.Models.Planner)
	set(&cfg.Models.Integrator, f.Models.Integrator)
	set(&cfg.Models.Reviewer, f.Models.Reviewer)
	if f.Review != nil {
		cfg.Review, cfg.ReviewFrom = *f.Review, ""
		if cfg.Review {
			cfg.ReviewFrom = reviewFromConfig
		}
	}
	for name, r := range f.Roles {
		cfg.Roles[name] = r // whole-role replacement
	}
	return nil
}

// nodeStrings accepts a scalar or a list of scalars.
func nodeStrings(n yaml.Node) ([]string, error) {
	switch n.Kind {
	case yaml.ScalarNode:
		return []string{n.Value}, nil
	case yaml.SequenceNode:
		out := make([]string, 0, len(n.Content))
		for _, c := range n.Content {
			if c.Kind != yaml.ScalarNode {
				return nil, errors.New("list items must be strings")
			}
			out = append(out, c.Value)
		}
		return out, nil
	}
	return nil, errors.New("must be a string or a list of strings")
}

// resolveVars applies project -> scenario -> user -> detected -> unset per
// variable. A project value over a scenario one records the override.
func resolveVars(root string, user, sc, proj map[string][]string) map[string]Var {
	detected := Detect(root)
	out := map[string]Var{}
	names := map[string]bool{}
	for _, m := range []map[string][]string{user, sc, proj, detected} {
		for k := range m {
			names[k] = true
		}
	}
	for _, k := range BuiltinVars {
		names[k] = true
	}
	for name := range names {
		switch {
		case proj[name] != nil:
			v := Var{Value: proj[name], Source: SourceProject}
			if sc[name] != nil {
				v.Overrides = SourceScenario
			}
			out[name] = v
		case sc[name] != nil:
			out[name] = Var{Value: sc[name], Source: SourceScenario}
		case user[name] != nil:
			out[name] = Var{Value: user[name], Source: SourceUser}
		case detected[name] != nil:
			out[name] = Var{Value: detected[name], Source: SourceDetected}
		default:
			out[name] = Var{Source: SourceUnset}
		}
	}
	return out
}

var varRef = regexp.MustCompile(`\$\{([^}]*)\}`)

func validate(cfg Config) error {
	if err := validateGenerated(cfg.Generated); err != nil {
		return err
	}
	if cfg.OnFailure != onFailureDrop && cfg.OnFailure != onFailureAbort {
		return fmt.Errorf("on_failure %q: want drop or abort", cfg.OnFailure)
	}
	roles := make([]string, 0, len(cfg.Roles))
	for name := range cfg.Roles {
		roles = append(roles, name)
	}
	sort.Strings(roles)
	for _, name := range roles {
		r := cfg.Roles[name]
		if name == reviewerRole {
			for _, t := range r.Tools {
				if slices.Contains(mutatingNames(), t) {
					return fmt.Errorf("role reviewer: read-only, tool %q not allowed", t)
				}
			}
		}
		// Only writes take ${var} expansion; prompts and tools are literal.
		for _, s := range r.Writes {
			for _, m := range varRef.FindAllStringSubmatch(s, -1) {
				if _, ok := cfg.Vars[m[1]]; !ok {
					return fmt.Errorf("role %s: unknown variable ${%s}", name, m[1])
				}
			}
		}
	}
	return nil
}

// mutatingNames lists the tool names that change files or run commands.
func mutatingNames() []string {
	var out []string
	for _, t := range tools.Mutating() {
		out = append(out, t.Name())
	}
	return out
}

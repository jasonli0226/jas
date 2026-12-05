package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/memory"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/scenario"
	"github.com/jasonli0226/jas-agent/settings"
	"github.com/jasonli0226/jas-agent/skills"
)

// env is everything a session needs that is settled before its log opens:
// settings, the key and redactor, the project and its trust decision, and
// the provider. `jas run` and the chat both build one with prepare.
type env struct {
	cfg    settings.Run
	layers settings.Layers // what the session resolves from (see Layers.ForProject)
	files  settings.Layers // the config files as written, for settings writes
	// settingsTrusted is the trust decision the settings were resolved under.
	// /reload may change pc.trusted; settings follow it at the next start.
	settingsTrusted bool
	flags           map[string]string // CLI flags from prepare; kept for mid-session reconfigure
	level           core.Level
	key             string
	auth            map[string]settings.AuthEntry // every stored key, for any provider
	root, home      string
	red             *core.Redactor
	policy          core.ExecPolicy
	pc              projectContext
	skillList       []skillMeta
	stdin           *bufio.Reader // shared by the trust prompt and jas run's approver
	interactive     bool
	trust           bool // --trust-project: reload keeps auto-trusting
	provider        providers.Provider
	profile         string          // active profile name
	profileSrc      settings.Source // the layer that chose it
	prof            profileState
	profHash        string // profile_hash of what pc and skillList loaded from prof
	mem             memoryState
	scenario        *scenario.Scenario // nil: none, untrusted or invalid
	scenarioErr     error              // set when the trusted file is invalid
}

// prepare resolves settings from flags, env and the Claude-style config
// layers (global / project / local), the API key, the project root, skills
// and the project trust decision. It sets reportRedactor once the key is
// known and prints warnings to stderr.
func prepare(ctx context.Context, flags map[string]string, trust bool) (*env, error) {
	home, err := settingsHome()
	if err != nil {
		return nil, err
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, fmt.Errorf("getwd: %w", err)
	}
	root := core.FindRoot(cwd)
	files, err := settings.LoadLayers(home, root)
	if err != nil {
		return nil, err
	}
	// Trust is decided before any setting is resolved: project and local
	// config live in the repository, so they apply only once it is trusted.
	// Project skills join that decision; user skills wait for the profile,
	// which project config can choose.
	var early []string // printed once the redactor exists
	if err := syncManualSkills(); err != nil {
		early = append(early, "manual skills: "+err.Error())
	}
	projectSkills, pw := skills.Discover(skills.ProjectSources(root), core.ExecPolicy{Root: root, Deny: denyPatterns(home)}.Denied)
	early = append(early, pw...)
	in := newSetupInput(ctx, home, root, files, early)
	pt, err := decideProjectTrust(root, home, projectSkills, in.interactive, trust, in.ask)
	if err != nil {
		return nil, err
	}
	in.trusted = pt.trusted
	var userSkills, chainSkills []skills.Skill
	in.afterProfile = func(policy core.ExecPolicy, prof profileState) []string {
		found, chain, uw := discoverUserSkills(policy, home, prof)
		userSkills, chainSkills = found, chain
		dirs := append([]string{policy.ProfileSkills}, policy.InheritedSkills...)
		return append(uw, skillsMigrationWarning(home, prof.name, dirs, found)...)
	}
	e, err := resolveEnv(flags, in)
	if err != nil {
		return nil, err
	}
	e.trust = trust
	e.scenario, e.scenarioErr = resolveScenario(pt, e.warn)
	e.policy.Protect = protectRules(e.scenario)
	pc := buildProjectContext(pt, projectSkills, userSkills, e.prof, e.red.Redact, e.warn)
	skillList, skillDirs := listedSkills(pc.skills)
	e.policy.ReadRoots = skillDirs
	e.policy, e.mem = loadMemory(e.policy, home, e.profile, root, e.layers, e.red.Redact, e.warn)
	e.pc, e.skillList = withMemory(pc, e.mem, !e.interactive), skillList
	e.profHash = hashProfile(e.prof, chainSkills, e.layers, e.red.Redact)
	return e, nil
}

// prepareNoProject is prepare for a session that belongs to no project
// (jas dream): the same settings, profile, key, redactor and provider, from
// the global and profile layers only. There is no trust prompt, no project
// skills or context file, and no memory section; root is used as given.
//
// keyless skips the API key requirement, for commands that call no model: a
// missing or unreadable key leaves e.key empty and the provider unusable.
func prepareNoProject(ctx context.Context, flags map[string]string, root string, keyless bool) (*env, error) {
	home, err := settingsHome()
	if err != nil {
		return nil, err
	}
	files, err := settings.LoadLayers(home, root)
	if err != nil {
		return nil, err
	}
	in := newSetupInput(ctx, home, root, files, nil)
	in.keyless = keyless
	return resolveEnv(flags, in)
}

// setupInput is what resolveEnv starts from: the jas home, the session root,
// the config files, whether project config applies, the warnings gathered so
// far, and the terminal the session talks to.
type setupInput struct {
	home, root  string
	files       settings.Layers
	trusted     bool
	early       []string // printed once the redactor exists
	stdin       *bufio.Reader
	interactive bool
	ask         func(prompt string) string
	// keyless: no model call follows, so a missing key is not an error.
	keyless bool
	// afterProfile, when set, runs once the profile is loaded, before the
	// settings are built; its warnings print with the others.
	afterProfile func(policy core.ExecPolicy, prof profileState) []string
}

func newSetupInput(ctx context.Context, home, root string, files settings.Layers, early []string) setupInput {
	stdin := bufio.NewReader(os.Stdin)
	return setupInput{
		home: home, root: root, files: files, early: early, stdin: stdin,
		interactive: isTerminal(int(os.Stdin.Fd())) && isTerminal(int(os.Stderr.Fd())), // tests replace isTerminal
		ask:         func(p string) string { return askLine(ctx, stdin, os.Stderr, p) },
	}
}

// resolveEnv loads the profile, resolves the settings, approval level, key
// and redactor, and builds the provider. It sets reportRedactor and prints
// every warning gathered so far. The env has no project context or memory.
func resolveEnv(flags map[string]string, in setupInput) (*env, error) {
	home, files, early := in.home, in.files, in.early
	layers, _ := files.ForProject(in.trusted) // warned below, once the profile layer is in
	name, profileSrc := settings.ResolveProfile(flags, os.Getenv, layers)
	settings.EnsureDefaultProfile(home)
	prof, profW, err := loadProfile(home, name, profileSrc)
	if err != nil {
		return nil, err
	}
	early = append(early, profW...)
	files = files.WithProfileChain(prof.name, prof.layer, prof.parentFiles())
	layers, lw := files.ForProject(in.trusted)
	early = append(early, lw...)
	policy := profilePolicy(core.ExecPolicy{Root: in.root, Deny: denyPatterns(home)}, home, prof)
	if in.afterProfile != nil {
		early = append(early, in.afterProfile(policy, prof)...)
	}

	cfg, err := settings.Resolve(flags, os.Getenv, layers).Build()
	if err != nil {
		return nil, usageErr("%v", err)
	}
	level, err := core.ParseLevel(cfg.Approve)
	if err != nil {
		return nil, usageErr("%v", err)
	}
	auth, err := loadAuthForRun(filepath.Join(home, authFile), cfg.Provider)
	if err != nil && !in.keyless {
		return nil, err
	}
	key, _, err := settings.ResolveKey(cfg.Provider, os.Getenv, auth)
	if err != nil && !in.keyless {
		return nil, usageErr("%v", err)
	}

	policy.MaxOutput, policy.RedactSkip = cfg.MaxToolOutput, cfg.RedactSkipPaths
	red := sessionRedactor(key, auth)
	reportRedactor = red
	e := &env{
		cfg: cfg, layers: layers, files: files, settingsTrusted: in.trusted, flags: flags, level: level, key: key, auth: auth,
		root: in.root, home: home, red: red, policy: policy, stdin: in.stdin, interactive: in.interactive,
		profile: prof.name, profileSrc: profileSrc, prof: prof, mem: memoryState{mode: memory.ModeOff},
	}
	e.provider = newProvider(home, cfg.BaseURL, key, providers.CacheMode(cfg.PromptCache), red.Redact, e.warn)
	for _, w := range append(early, cfg.Warnings...) {
		e.warn(w)
	}
	return e, nil
}

// warn prints a redacted, sanitized jas warning to stderr.
func (e *env) warn(w string) {
	fmt.Fprintln(os.Stderr, core.Sanitize(e.red.Redact("jas: "+w)))
}

// authKeys returns every secret the auth file can put in a request: literal
// keys and the current values of env references, so all of them are
// redacted no matter which provider a session picks.
func authKeys(auth map[string]settings.AuthEntry, env func(string) string) []string {
	keys := make([]string, 0, len(auth))
	for _, e := range auth {
		if e.Key != "" {
			keys = append(keys, e.Key)
		}
		if name := strings.TrimPrefix(e.Env, "$"); name != "" {
			keys = append(keys, env(name))
		}
	}
	return keys
}

// sessionRedactor redacts the resolved API key and every key the auth file
// can put in a request.
func sessionRedactor(key string, auth map[string]settings.AuthEntry) *core.Redactor {
	return newRedactor(append([]string{key}, authKeys(auth, os.Getenv)...)...)
}

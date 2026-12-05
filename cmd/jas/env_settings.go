package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/settings"
	"github.com/jasonli0226/jas-agent/skills"
)

// profilePolicy sets the read exceptions for ps's skills: the active
// profile's skills directory, its parents' (nearest first), and the exact
// home deny pattern the lifts drop. JasHome enables the home write lift:
// must-ask writes into any profile directory under the jas home.
func profilePolicy(p core.ExecPolicy, home string, ps profileState) core.ExecPolicy {
	p.ProfileSkills = filepath.Join(settings.ProfileDir(home, ps.name), "skills")
	p.InheritedSkills = ps.inheritedSkillDirs()
	p.HomeDeny = homeDenyPattern(home)
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		p.JasHome = resolved
	}
	return p
}

// discoverUserSkills finds the user-level skills: the chain's (see
// discoverChainSkills), then the built-in manual, which a same-named chain
// skill shadows with a warning. All are read under the profile read scope,
// which lifts the jas home deny for the chain's skills directories only. A
// skills directory the lift refuses (a link into the jas home) is skipped
// with one warning. chain is the chain's skills alone, for profileHash.
func discoverUserSkills(policy core.ExecPolicy, home string, ps profileState) (found, chain []skills.Skill, warns []string) {
	denied := policy.ProfileScope().Denied
	folders, fw := chainSkillFolders(policy, home, ps)
	chain, cw := discoverChainSkills(folders, home, denied)
	manual, mw := skills.Discover(skills.BuiltinSources(manualDir()), denied)
	found, sw := skills.Merge(chain, manual)
	return found, chain, slices.Concat(fw, cw, mw, sw)
}

// chainFolder is one chain profile's skills folder as discovery reads it:
// the profile (whose exclude applies to the folders after it) and the
// folder's sources, nil when the read exception refuses it.
type chainFolder struct {
	part profilePart
	srcs []skills.Source
}

// chainSkillFolders is one folder per profile of ps's chain: the active
// profile's (policy.ProfileSkills, which profilePolicy derives from ps),
// then each parent's, nearest first. A folder and its profile both come
// from ps, so they cannot drift apart. A folder the read exception refuses
// gets no sources and a warning.
func chainSkillFolders(policy core.ExecPolicy, home string, ps profileState) ([]chainFolder, []string) {
	parts := ps.parts()
	folders := make([]chainFolder, 0, len(parts))
	var warns []string
	active := chainFolder{part: parts[len(parts)-1]}
	if why := policy.ProfileSkillsIgnored(); why != "" {
		warns = append(warns, why)
	} else {
		active.srcs = skills.ProfileSources(policy.ProfileSkills, home)
	}
	folders = append(folders, active)
	for _, p := range ps.ancestors() {
		one := policy
		one.InheritedSkills = []string{p.skillsDir}
		f := chainFolder{part: p}
		if why := one.InheritedSkillsIgnored(); len(why) > 0 {
			warns = append(warns, why...)
		} else {
			f.srcs = skills.ProfileSources(p.skillsDir, home)
		}
		folders = append(folders, f)
	}
	return folders, warns
}

// denyPatterns are the paths no tool or skill discovery may read.
func denyPatterns(home string) []string {
	return []string{homeDenyPattern(home), sessionsDenyPattern, leftoverWorktreesDenyPattern}
}

// saveSettingsFile writes a settings file the owner changed through jas. A
// project or local file is part of the trust bundle, so when the project's
// trust was remembered it is re-recorded for the new bytes: the owner's own
// edit does not ask again, while anyone else's edit still does.
func saveSettingsFile(root, home string, scope settings.Scope, path string, f settings.File) error {
	if scope == settings.ScopeGlobal {
		return f.Save(path)
	}
	store := trustStore(home)
	denied := core.ExecPolicy{Root: root, Deny: denyPatterns(home)}.Denied
	remembered, err := store.Check(root, currentTrustBundle(root, denied))
	if err != nil {
		return err
	}
	if err := f.Save(path); err != nil {
		return err
	}
	if !remembered {
		return nil
	}
	return store.Trust(root, currentTrustBundle(root, denied))
}

// projectWritable refuses a mid-session write to the project or local file
// of an untrusted project: the session ignores those files, so the change
// would silently do nothing.
func (e *env) projectWritable(scope settings.Scope) error {
	if scope == settings.ScopeGlobal || scope == settings.ScopeProfile || e.settingsTrusted {
		return nil
	}
	return fmt.Errorf("project not trusted, so this session ignores %s config: restart with --trust-project (or answer always) to use it, or set it globally", scope)
}

// setFile records a settings write and recomputes what the session reads. A
// profile write replaces the active profile's layer (and the copy a /reload
// keeps).
func (e *env) setFile(scope settings.Scope, f settings.File) {
	if scope == settings.ScopeProfile {
		e.files = e.files.WithProfile(e.activeProfile(), f)
		e.prof.layer = f
	} else {
		e.files = e.files.WithFile(scope, f)
	}
	e.layers, _ = e.files.ForProject(e.settingsTrusted) // user-only keys were warned about at start
}

// window returns the context window for model and whether it is known.
func (e *env) window(model string) (int, bool) {
	return settings.ContextWindow(model, e.layers.ContextOverrides())
}

// budget is a fresh context budget for model.
func (e *env) budget(model string) *core.Budget {
	w, _ := e.window(model)
	return &core.Budget{Window: w, Cap: e.cfg.ContextMaxTokens, ElideAt: e.cfg.ElideAt, Keep: e.cfg.KeepToolResults}
}

// warnUnknownWindow prints jas run's notice when model's window is a guess.
func (e *env) warnUnknownWindow(model string) {
	if window, known := e.window(model); !known {
		fmt.Fprintln(os.Stderr, e.red.Redact(fmt.Sprintf("jas: unknown context window for model %q; assuming %d tokens (set models.%s.context_window)", model, window, model)))
	}
}

// sessionMeta is the session_started / session_resumed payload jas adds.
func (e *env) sessionMeta(model string) map[string]any {
	window, known := e.window(model)
	meta := map[string]any{
		"profile": e.activeProfile(), "provider": e.cfg.Provider, "base_url": e.cfg.BaseURL, "approve": e.level.String(), "root": e.root, "context_files": e.pc.files, "skills": e.skillList,
		"context_window": window, "window_known": known, "web_tools": e.cfg.WebTools,
	}
	if e.cfg.ReasoningEffort != "" {
		meta["reasoning_effort"] = e.cfg.ReasoningEffort
	}
	if mem := e.mem.meta(); mem != nil {
		meta["memory"] = mem
	}
	return e.withProfileReceipt(meta)
}

// skillsMigrationWarning is the one-time notice for users whose skills sit in
// the folders earlier jas versions read; it marks itself shown.
func skillsMigrationWarning(home, profile string, profileSkillsDirs []string, found []skills.Skill) []string {
	userHome, _ := os.UserHomeDir()
	userConfig, _ := os.UserConfigDir()
	n := migrationNotice(home, profile, userHome, userConfig, countProfileSkills(found, profileSkillsDirs))
	if n == "" {
		return nil
	}
	markSkillsNotice(home, profile)
	return []string{n}
}

package main

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/settings"
	"github.com/jasonli0226/jas-agent/skills"
	"github.com/jasonli0226/jas-agent/tui"
)

// Models offers the configured model (bare or qualified), the models with
// stored overrides, the context-window catalog qualified by its provider,
// and every other configured provider's current model.
func (b *chatBackend) Models() []string {
	var names []string
	for _, m := range append(b.e.layers.ModelNames(), b.e.cfg.Model) {
		names = append(names, b.qualified(m))
	}
	if b.e.cfg.Provider == settings.ProviderOpenRouter {
		for _, id := range settings.CatalogModels() {
			names = append(names, b.qualified(id))
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// qualified prefixes model with its provider unless it already names one.
// The legacy custom default is left bare: "custom/…" names no endpoint.
func (b *chatBackend) qualified(model string) string {
	if _, _, ok := settings.SplitModelRef(model, b.e.layers.Merged().KnownProvider); ok {
		return model
	}
	if b.e.cfg.Provider != "" && b.e.cfg.Provider != settings.ProviderCustom {
		return b.e.cfg.Provider + "/" + model
	}
	return model
}

// ProviderOf names the provider a model reference resolves to: for the
// picker's cross-provider refusal. Bare ids resolve to the default provider.
func (b *chatBackend) ProviderOf(model string) string {
	name, _, _, err := b.providerFor(model)
	if err != nil {
		return ""
	}
	return name
}

// BareModel resolves a model reference to the bare id on the provider it
// names; a ref with no known provider is a bare id itself (OpenRouter ids
// carry slashes). Unresolvable refs come back unchanged, so a bad switch
// fails at the provider instead of silently here.
func (b *chatBackend) BareModel(ref string) string {
	_, _, bare, err := b.providerFor(ref)
	if err != nil {
		return ref
	}
	return bare
}

// Window is model's context window, DefaultContextWindow (known=false)
// when neither the catalog nor models.<name>.context_window has it.
func (b *chatBackend) Window(model string) (int, bool) {
	return b.e.window(model)
}

// SetDefaultModel stores model as the default in the global config.json, so a
// new jas starts on it. The picked reference is stored verbatim: a qualified
// one ("vllm/qwen3") keeps naming its provider, a bare id stays on the default.
// /settings defaults to local scope; Ctrl+S keeps writing global for compat.
func (b *chatBackend) SetDefaultModel(model string) error {
	if err := b.writeSetting(settings.ScopeGlobal, "model", model); err != nil {
		return err
	}
	// Keep the reference the user picked (e.g. "openrouter/gpt-5.2"), not the
	// bare id Build resolves for the wire.
	b.envMu.Lock()
	b.e.cfg.Model = model
	b.envMu.Unlock()
	return nil
}

// DefaultSettingsScope is the write scope /settings uses when none is given:
// local, or global when this session ignores the project's settings
// (untrusted) and a local write would do nothing.
func (b *chatBackend) DefaultSettingsScope() string {
	if !b.e.settingsTrusted {
		return string(settings.ScopeGlobal)
	}
	return string(settings.ScopeLocal)
}

// ListSettings returns every plain key's effective value and source, then
// model overrides, for /settings.
func (b *chatBackend) ListSettings() []tui.SettingLine {
	eff := settings.Resolve(b.e.flags, os.Getenv, b.e.layers)
	var out []tui.SettingLine
	for _, k := range settings.Keys {
		v := eff[k.Name]
		raw := v.Raw
		if raw == "" {
			raw = "(not set)"
		}
		out = append(out, tui.SettingLine{Key: k.Name, Value: raw, Source: string(v.Source), Options: k.Options})
	}
	for _, n := range b.e.layers.ModelNames() {
		w, src, ok := b.e.layers.ModelSource(n)
		if !ok {
			continue
		}
		out = append(out, tui.SettingLine{
			Key: "models." + n + ".context_window", Value: fmt.Sprintf("%d", w), Source: string(src),
		})
	}
	return out
}

// GetSetting returns one effective setting (plain key or models.*).
func (b *chatBackend) GetSetting(key string) (tui.SettingLine, error) {
	if spec, plain := settings.LookupKey(key); plain {
		v := settings.Resolve(b.e.flags, os.Getenv, b.e.layers)[key]
		raw := v.Raw
		if raw == "" {
			raw = "(not set)"
		}
		return tui.SettingLine{Key: key, Value: raw, Source: string(v.Source), Options: spec.Options}, nil
	}
	name, ok := modelKeyName(key)
	if !ok {
		return tui.SettingLine{}, fmt.Errorf("unknown setting %q", key)
	}
	w, src, found := b.e.layers.ModelSource(name)
	if !found {
		return tui.SettingLine{}, fmt.Errorf("%s is not set", key)
	}
	return tui.SettingLine{Key: key, Value: fmt.Sprintf("%d", w), Source: string(src)}, nil
}

func modelKeyName(key string) (string, bool) {
	const prefix, suffix = "models.", ".context_window"
	if !strings.HasPrefix(key, prefix) || !strings.HasSuffix(key, suffix) {
		return "", false
	}
	name := strings.TrimSuffix(strings.TrimPrefix(key, prefix), suffix)
	return name, name != ""
}

// SetSetting writes key=value to scope (global|profile|project|local) and refreshes
// the effective Run config. Empty scope uses DefaultSettingsScope.
func (b *chatBackend) SetSetting(scope, key, value string) error {
	s, err := parseWriteScope(scope, b.DefaultSettingsScope())
	if err != nil {
		return err
	}
	return b.writeSetting(s, key, value)
}

// UnsetSetting removes key from scope and refreshes the effective Run config.
func (b *chatBackend) UnsetSetting(scope, key string) error {
	s, err := parseWriteScope(scope, b.DefaultSettingsScope())
	if err != nil {
		return err
	}
	return b.unsetSetting(s, key)
}

// SettingNote is what the confirmation of a write of key to scope adds when
// scope is the profile's and a parent profile also sets key (see
// inheritedNote); "" otherwise.
func (b *chatBackend) SettingNote(scope, key string, unset bool) string {
	s, err := parseWriteScope(scope, b.DefaultSettingsScope())
	if err != nil {
		return ""
	}
	return inheritedNote(b.e.files, s, key, unset)
}

func parseWriteScope(scope, def string) (settings.Scope, error) {
	if scope == "" {
		scope = def
	}
	return settings.ParseScope(scope)
}

func (b *chatBackend) writeSetting(scope settings.Scope, key, value string) error {
	if err := settings.CheckWriteScope(key, scope); err != nil {
		return err
	}
	return b.changeSetting(scope, func(f settings.File) (settings.File, error) { return f.Set(key, value) })
}

func (b *chatBackend) unsetSetting(scope settings.Scope, key string) error {
	return b.changeSetting(scope, func(f settings.File) (settings.File, error) { return f.Unset(key) })
}

// changeSetting applies change to scope's file, saves it and recomputes the
// effective settings. The profile scope is the chat's active profile's
// config.json (as `jas config --in-profile` writes it): outside the project,
// so it needs no project trust and has no trust bundle to refresh.
func (b *chatBackend) changeSetting(scope settings.Scope, change func(settings.File) (settings.File, error)) error {
	e := b.e
	path, err := scope.PathFor(e.home, e.root, e.activeProfile())
	if err != nil {
		return err
	}
	if err := e.projectWritable(scope); err != nil {
		return err
	}
	next, err := change(e.files.File(scope))
	if err != nil {
		return err
	}
	if scope == settings.ScopeProfile {
		err = next.Save(path)
	} else {
		err = saveSettingsFile(e.root, e.home, scope, path, next)
	}
	if err != nil {
		return err
	}
	b.envMu.Lock()
	defer b.envMu.Unlock()
	e.setFile(scope, next)
	return b.reconfigure()
}

// reconfigure rebuilds e.cfg, and the exec policy's settings-driven fields,
// from flags + env + layers after a settings write. Sessions copy both at
// start, so the change reaches the next /new. The caller holds envMu.
func (b *chatBackend) reconfigure() error {
	cfg, err := settings.Resolve(b.e.flags, os.Getenv, b.e.layers).Build()
	if err != nil {
		return err
	}
	level, err := core.ParseLevel(cfg.Approve)
	if err != nil {
		return err
	}
	b.e.cfg, b.e.level = cfg, level
	b.e.policy.MaxOutput, b.e.policy.RedactSkip = cfg.MaxToolOutput, cfg.RedactSkipPaths
	return nil
}

// SkillNames lists every skill the user can invoke, including those hidden
// from the model.
func (b *chatBackend) SkillNames() []string {
	names := make([]string, 0, len(b.e.pc.skills))
	for _, s := range b.e.pc.skills {
		names = append(names, s.Name)
	}
	slices.Sort(names)
	return names
}

// ContextFiles lists the context file and project skills that were offered
// to this session; Loaded is the trust decision.
func (b *chatBackend) ContextFiles() []tui.ContextFile {
	files := make([]tui.ContextFile, len(b.e.pc.files))
	for i, f := range b.e.pc.files {
		files[i] = tui.ContextFile{Path: f.Path, Loaded: f.Loaded}
	}
	return files
}

// SkillFiles maps each skill's SKILL.md path to its name, so the chat can
// show the model loading one as a skill row.
func (b *chatBackend) SkillFiles() map[string]string {
	home := catalogHome()
	files := make(map[string]string, 2*len(b.e.pc.skills))
	for _, s := range b.e.pc.skills {
		files[s.Location] = s.Name
		files[skills.DisplayPath(s.Location, home)] = s.Name // the catalog's ~/ form
	}
	return files
}

// SkillPrompt is the user message that invokes skill name with text.
func (b *chatBackend) SkillPrompt(name, text string) (string, bool) {
	i := slices.IndexFunc(b.e.pc.skills, func(s skills.Skill) bool { return s.Name == name })
	if i < 0 {
		return "", false
	}
	s := b.e.pc.skills[i]
	p := fmt.Sprintf("Use the \"%s\" skill for this request. Its instructions (%s):\n\n%s", s.Name, skills.DisplayPath(s.Location, catalogHome()), strings.TrimSpace(string(s.Content)))
	if text = strings.TrimSpace(text); text != "" {
		p += "\n\n" + text
	}
	return b.e.red.Redact(p), true
}

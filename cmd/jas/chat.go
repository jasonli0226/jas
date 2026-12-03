package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/memory"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/sessions"
	"github.com/jasonli0226/jas-agent/settings"
	"github.com/jasonli0226/jas-agent/skills"
	"github.com/jasonli0226/jas-agent/tasks"
	"github.com/jasonli0226/jas-agent/tools"
	"github.com/jasonli0226/jas-agent/tui"
)

// sessionListLimit caps the sessions offered by /resume.
const sessionListLimit = 20

// tasksDir holds a chat session's background task logs, next to its events
// file.
const tasksDir = "tasks"

// isTerminal reports whether fd is a terminal; tests replace it.
var isTerminal = term.IsTerminal

type chatArgs struct {
	cont  bool   // --continue: resume this project's newest session
	name  string // --name: title for the session
	trust bool   // --trust-project
	flags map[string]string
}

// chatCmd runs the inline chat: `jas [--continue] [flags]`.
func chatCmd(ctx context.Context, args []string) error {
	ca, err := parseChat(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, usage)
		return nil
	}
	if err != nil {
		return err
	}
	if err := onboardIfNeeded(); err != nil {
		return err
	}
	// Checked before prepare, whose trust prompt would otherwise read a pipe.
	if !isTerminal(int(os.Stdin.Fd())) || !isTerminal(int(os.Stdout.Fd())) {
		return usageErr(`the chat needs a terminal; use jas run "task"`)
	}
	e, err := prepare(ctx, ca.flags, ca.trust)
	if err != nil {
		return err
	}
	if ctx.Err() != nil { // Ctrl-C at the trust prompt: never start the chat
		return interrupted()
	}
	if e.scenarioErr != nil {
		e.warn(scenarioErrNotice(e.scenarioErr))
	}
	e.warnUnknownWindow(e.cfg.Model)
	return chatExit(ctx, tui.Run(ctx, &chatBackend{e: e, memFresh: true}, tui.Options{
		Level: e.level, Model: e.cfg.Model, Root: e.root, Windows: runtime.GOOS == "windows", Version: version,
		Continue: ca.cont, Name: ca.name, Now: time.Now, Redact: e.red.Redact,
		Hints: e.cfg.Hints, WebTools: e.cfg.WebTools,
	}, os.Stdin, os.Stdout))
}

// chatExit maps the program being killed by a cancelled ctx (a signal) to the
// interrupted exit code, which report prints nothing for.
func chatExit(ctx context.Context, err error) error {
	return chatExitWarn(ctx, err, func(w string) {
		if reportRedactor != nil {
			w = reportRedactor.Redact(w)
		}
		fmt.Fprintln(os.Stderr, core.Sanitize("jas: "+w))
	})
}

// chatExitWarn is chatExit with the warning sink: errors that came with the
// kill (closing the session failed, say) are warned about, not dropped.
func chatExitWarn(ctx context.Context, err error, warn func(string)) error {
	if ctx.Err() == nil || !errors.Is(err, tea.ErrProgramKilled) {
		return err
	}
	for _, e := range flatten(err) {
		if !errors.Is(e, tea.ErrProgramKilled) {
			warn(e.Error())
		}
	}
	return interrupted()
}

// flatten lists the leaves of a tree of errors.Join errors.
func flatten(err error) []error {
	j, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return []error{err}
	}
	var out []error
	for _, e := range j.Unwrap() {
		out = append(out, flatten(e)...)
	}
	return out
}

func interrupted() error {
	return &core.ExitError{Code: core.ExitInterrupted, Reason: "interrupted"}
}

// parseName normalizes a --name value; passing it blank is a usage error.
func parseName(fs *flag.FlagSet, name string) (string, error) {
	passed := false
	fs.Visit(func(f *flag.Flag) { passed = passed || f.Name == "name" })
	name = core.NormalizeTitle(name)
	if passed && name == "" {
		return "", usageErr("--name needs a non-empty title")
	}
	return name, nil
}

// parseChat reads the chat flags: the setting flags plus --continue, --name
// and --trust-project. A task argument belongs to `jas run`.
func parseChat(args []string) (chatArgs, error) {
	fs := flag.NewFlagSet("jas", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var ca chatArgs
	fs.BoolVar(&ca.cont, "continue", false, "resume this project's newest session")
	fs.StringVar(&ca.name, "name", "", "title for the session")
	fs.BoolVar(&ca.trust, "trust-project", false, "load the project context file without asking")
	for _, k := range settings.Keys {
		if k.Flag {
			fs.String(strings.ReplaceAll(k.Name, "_", "-"), "", k.Name+" (overrides "+k.EnvName()+" and stored config)")
		}
	}
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return ca, err
	} else if err != nil {
		return ca, usageErr("%v", err)
	}
	if fs.NArg() > 0 {
		return ca, usageErr(`unexpected argument %q; to run one task use jas run "task"`, fs.Arg(0))
	}
	var err error
	if ca.name, err = parseName(fs, ca.name); err != nil {
		return ca, err
	}
	ca.flags = map[string]string{}
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "continue" && f.Name != "trust-project" && f.Name != "name" {
			ca.flags[strings.ReplaceAll(f.Name, "-", "_")] = f.Value.String()
		}
	})
	return ca, nil
}

// chatBackend is the chat's tui.Backend over the real settings, provider,
// redaction, trust decision and skills.
type chatBackend struct {
	e *env
	// envMu guards the env fields a researcher's factory reads (cfg, policy,
	// pc, red) between the chat's writers (/reload, /new's reload,
	// /profile, settings writes) and the factory, which runs on whatever
	// starts a researcher. Writers hold it across the whole change, so the
	// factory never sees half of one. Some writers (SetSetting,
	// UnsetSetting, SetDefaultModel) run on Update and are safe only
	// because /settings, /model etc. are refused while m.reloading or the
	// model is busy; a new Update-side writer must keep that guarantee or
	// take envMu itself.
	envMu sync.Mutex
	// memGuard is the chat's memory write guard, republished with the
	// memory each new session, /reload and profile switch loads; nil: off.
	memGuard atomic.Pointer[memory.Guard]
	// memFresh is true while env's memory is the one prepare just loaded:
	// the chat's first session starts on it without loading it again.
	memFresh bool
	// wrote is set when a write or edit succeeds; TakeTouched resets it.
	wrote atomic.Bool
	// checkLog is the live session's log, for /check's check_ran.
	checkLog atomic.Pointer[checkLogRef]
	// main is the live session and its task manager: a researcher of that
	// manager starts on the session's current model (after /model).
	main atomic.Pointer[liveRef]
}

// liveRef is a live session and the task manager it owns.
type liveRef struct {
	s  *core.Session
	tk *tasks.Manager
}

// loadSessionMemory reloads memory for a session about to start (/new,
// /resume), so a note or a memory setting changed since takes effect, and
// returns its warnings as notices.
func (b *chatBackend) loadSessionMemory() []string {
	if b.memFresh {
		b.memFresh = false
		return nil
	}
	b.envMu.Lock()
	defer b.envMu.Unlock()
	return b.e.refreshMemory()
}

// publishMemoryGuard makes env's memory the one the chat's sessions check
// writes against.
func (b *chatBackend) publishMemoryGuard() {
	m := b.e.mem
	if !m.on() && m.dirs.Profile != "" {
		// memory off but the dirs are known: refuse writes into the
		// profile memory outright, so the home lift's must-ask prompt
		// cannot be approved into populating unread notes.
		m.mode = memory.ModeOffRefused
	}
	b.memGuard.Store(newMemoryGuard(m, !b.e.interactive, b.e.red.Redact))
}

// checkMemoryWrite is the chat's Executor.WriteGuard: the current guard, so
// a /reload or profile switch reaches a running session.
func (b *chatBackend) checkMemoryWrite(tool, resolved string, existed bool, newContent string) error {
	g := b.memGuard.Load()
	if g == nil {
		return nil
	}
	return g.Check(tool, resolved, existed, newContent)
}

// precheckMemoryWrite is the chat's Executor.WritePrecheck, against the
// current guard like checkMemoryWrite.
func (b *chatBackend) precheckMemoryWrite(tool, resolved string) error {
	g := b.memGuard.Load()
	if g == nil {
		return nil
	}
	return g.Precheck(tool, resolved)
}

var _ tui.Backend = (*chatBackend)(nil)

// providerFor resolves a model reference to its provider (name and
// endpoint) and the bare model id. A qualified ref ("vllm/qwen3") picks the
// named provider; a bare id stays on the default one from settings.
func (b *chatBackend) providerFor(model string) (name, baseURL, bare string, err error) {
	name, baseURL, bare, err = b.e.layers.Merged().ResolveModel(model, b.e.cfg.Provider, b.e.cfg.BaseURL)
	return name, baseURL, bare, err
}

// provider builds the Chat Completions client for a resolved provider.
func (b *chatBackend) provider(name, baseURL string) (providers.Provider, error) {
	key, _, err := settings.ResolveKey(name, os.Getenv, b.e.auth)
	if err != nil {
		return nil, err
	}
	return &providers.OpenAI{BaseURL: baseURL, APIKey: key, IdleTimeout: sseIdleTimeout}, nil
}

// NewSession starts a session in a new directory under <home>/sessions.
func (b *chatBackend) NewSession(model string, ui core.UI, gate core.Gate) (*tui.Live, error) {
	provName, baseURL, bare, err := b.providerFor(model)
	if err != nil {
		return nil, err
	}
	prov, err := b.provider(provName, baseURL)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(b.e.home, sessionsDir, core.NewSessionID(time.Now()), eventsFile)
	log, err := core.OpenEventLog(path, nil, b.e.red.Redact)
	if err != nil {
		return nil, err
	}
	rec := b.record(path)
	memNotices := b.loadSessionMemory()
	c, tk := b.configProv(prov, provName, baseURL, bare, log, ui, gate, sessionTasks(path, 1, nil, nil))
	rec.attach(&c, b.e.root)
	b.trackWrites(c.Exec) // after attach, which sets Touched
	s, err := core.NewSession(c)
	if err != nil {
		err = errors.Join(err, rec.close(), log.Close())
		removeUnstartedSession(path)
		return nil, err
	}
	live := b.live(provName, path, model, log, s, c.Budget, rec, tk, nil)
	live.Notices = memNotices
	return live, nil
}

// removeUnstartedSession deletes a new session's directory when its log never
// got session_started written (NewSession failed on it), so /resume does not
// list a session that cannot be replayed. A log with any complete line stays.
func removeUnstartedSession(path string) {
	b, err := os.ReadFile(path)
	if err != nil || bytes.ContainsRune(b, '\n') {
		return
	}
	_ = os.RemoveAll(filepath.Dir(path))
}

// Resume reopens a saved session. The log is opened first: its lock tells
// whether another jas has the session open.
func (b *chatBackend) Resume(path string, ui core.UI, gate core.Gate) (*tui.Live, []string, error) {
	id := filepath.Base(filepath.Dir(path))
	log, err := core.OpenEventLog(path, nil, b.e.red.Redact)
	if errors.Is(err, core.ErrSessionLocked) {
		return nil, nil, fmt.Errorf("session %s is open in another jas process: %w", id, err)
	}
	if err != nil {
		return nil, nil, err
	}
	st, err := core.Replay(path)
	if err != nil {
		return nil, nil, errors.Join(err, log.Close())
	}
	model, notice := core.ResumeModel(st, b.e.cfg.BaseURL, b.e.cfg.Model)
	provName, baseURL, bare, err := b.providerFor(model)
	if err != nil {
		return nil, nil, errors.Join(err, log.Close())
	}
	prov, err := b.provider(provName, baseURL) // resume picks the recorded model's provider
	if err != nil {
		return nil, nil, errors.Join(err, log.Close())
	}
	rec := b.record(path)
	memNotices := b.loadSessionMemory() // a resumed session sees the current index
	c, tk := b.configProv(prov, provName, baseURL, bare, log, ui, gate, sessionTasks(path, st.MaxTaskID+1, st.PendingTasks, st.TaskEvents))
	rec.attach(&c, b.e.root)
	b.trackWrites(c.Exec) // after attach, which sets Touched
	s, err := core.ResumeSession(c, st)
	if err != nil {
		return nil, nil, errors.Join(err, rec.close(), log.Close())
	}
	notices := append(slices.Clone(st.Notices), memNotices...)
	if notice != "" {
		notices = append(notices, notice)
	}
	if active := b.e.activeProfile(); st.Profile != "" && st.Profile != active {
		notices = append(notices, fmt.Sprintf("session was on profile %q; continuing on %q", st.Profile, active))
	}
	return b.live(provName, path, model, log, s, c.Budget, rec, tk, st.TaskEvents), notices, nil
}

// sessionTasks is where the task manager of the session logging to path
// starts: its job logs go next to the events file, ids from next, and the
// pending results (a resumed session's undelivered ones) are held. known
// seeds the pre-resume tasks, so /tasks knows their state and log paths.
func sessionTasks(path string, next int, pending []core.PendingTask, known []core.TaskEvent) tasks.Config {
	return tasks.Config{Dir: filepath.Join(filepath.Dir(path), tasksDir), NextID: next, Pending: pending, Known: known}
}

// configProv is the session setup shared by NewSession and Resume, for the
// provider the model resolves to. The system prompt always comes from the
// current trust decision, never from the file. Compaction is on in the chat
// only; jas run leaves it off. So are background tasks: tc seeds the
// session's task manager, which logs to the UI-forwarding log so task events
// reach the transcript, whose held results go out after a tool-results
// message (Inject), and which starts researchers when gate can park their
// prompts (researchFactory).
func (b *chatBackend) configProv(prov providers.Provider, provName, baseURL, model string, log core.EventLog, ui core.UI, gate core.Gate, tc tasks.Config) (core.SessionConfig, *tasks.Manager) {
	e := b.e
	ui = core.NewRedactingUI(ui, e.red.Redact)
	log = core.NewUILog(log, ui)
	tc.Policy, tc.Log, tc.Redact = e.policy, log, e.red.Redact
	var tk *tasks.Manager
	tc.Research = b.researchFactory(prov, b.currentModel(model, &tk), gate)
	tk = tasks.New(tc)
	toolset := e.scenarioTools(true) // the chat asks for an approve: always tool
	toolset = append(toolset, tasks.Tools(tk)...)
	b.publishMemoryGuard()
	exec := &core.Executor{
		Reg:    core.NewRegistry(toolset...),
		Policy: e.policy, Gate: gate, Log: log, Filter: e.red.Filter, Redact: e.red.Redact,
		WriteGuard: b.checkMemoryWrite, WritePrecheck: b.precheckMemoryWrite,
	}
	e.wireScenario(exec, log)
	meta := e.sessionMeta(model)
	meta["provider"], meta["base_url"] = provName, baseURL
	if sc := e.scenarioMeta(); sc != nil {
		meta["scenario"] = sc
	}
	return core.SessionConfig{
		Provider: prov, Model: model, System: e.pc.system,
		Exec: exec, Log: log, UI: ui, MaxTurns: e.cfg.MaxTurns,
		Budget: e.budget(model), Meta: meta,
		Compact:   &core.CompactConfig{Reserve: e.cfg.CompactReserve, Keep: e.cfg.CompactKeep, Model: e.cfg.CompactModel},
		MaxOutput: e.cfg.MaxOutputTokens, ReasoningEffort: e.cfg.ReasoningEffort,
		Inject: injectTasks(tk),
	}, tk
}

// currentModel is the model a researcher of *tk starts on: its session's
// current one once that session is live, else model (the one it opens on).
func (b *chatBackend) currentModel(model string, tk **tasks.Manager) func() string {
	return func() string {
		if r := b.main.Load(); r != nil && r.tk == *tk {
			return r.s.Model()
		}
		return model
	}
}

// injectTasks hands tk's held results to the agent after a tool-results
// message, logged with the task ids.
func injectTasks(tk *tasks.Manager) func() (string, map[string]any) {
	return func() (string, map[string]any) {
		text, ids := tk.Deliver("inject")
		if text == "" {
			return "", nil
		}
		return text, map[string]any{"tasks": ids}
	}
}

// live wraps an open session for the chat. Close stops its tasks first, so
// their task_finished events land before session_ended.
func (b *chatBackend) live(provName, path, model string, log core.EventLog, s *core.Session, bud *core.Budget, rec chatRecord, tk *tasks.Manager, taskEvents []core.TaskEvent) *tui.Live {
	b.checkLog.Store(&checkLogRef{log: log})
	b.main.Store(&liveRef{s: s, tk: tk})
	return &tui.Live{
		Session: s, ID: filepath.Base(filepath.Dir(path)), Path: path, Model: model, Provider: provName, Budget: bud,
		Tasks: tk, TaskEvents: taskEvents,
		Close: func(status string, code int) error {
			tk.StopAll()
			return errors.Join(s.Close(status, code), rec.close(), log.Close())
		},
	}
}

// chatRecord is a chat session's record and its heartbeat. A zero value (the
// record could not be written) does nothing: records are advisory, and the
// chat has no stderr line to report the failure on.
type chatRecord struct {
	h    *sessions.Handle
	stop context.CancelFunc
}

// record registers the chat session whose log is path.
func (b *chatBackend) record(path string) chatRecord {
	ctx, stop := context.WithCancel(context.Background())
	h, err := registerRecord(ctx, b.e.root, "chat", path, "", b.e.red.Redact)
	if err != nil {
		stop()
		return chatRecord{}
	}
	return chatRecord{h: h, stop: stop}
}

// attach wires the record into a session config.
func (r chatRecord) attach(c *core.SessionConfig, root string) {
	if r.h == nil {
		return
	}
	c.Exec.Touched = touchHook(r.h, root)
	c.Meta["record_path"] = r.h.Path()
}

func (r chatRecord) close() error {
	if r.h == nil {
		return nil
	}
	r.stop()
	return r.h.Close()
}

// Sessions lists this project's saved sessions, newest first, leaving out
// the one at path exclude.
func (b *chatBackend) Sessions(exclude string) ([]core.SessionInfo, error) {
	all, err := core.ListSessions(filepath.Join(b.e.home, sessionsDir), b.e.root, sessionListLimit)
	if err != nil {
		return nil, err
	}
	if exclude == "" {
		return all, nil
	}
	exclude = filepath.Clean(exclude)
	return slices.DeleteFunc(all, func(i core.SessionInfo) bool { return filepath.Clean(i.Path) == exclude }), nil
}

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

// ReloadContext rediscovers skills, project context and memory for a
// session about to start (/new), so it sees what is on disk now. ask is the
// trust prompt (nil skips untrusted content). On error env is unchanged.
func (b *chatBackend) ReloadContext(ask func(string) string) ([]string, error) {
	notices, _, err := b.reloadContext(ask)
	if err != nil {
		return nil, err
	}
	b.memFresh = true // just loaded: NewSession need not load memory again
	return notices, nil
}

// reloadContext is env's reloadContext, then publishes the memory guard it
// starts on.
func (b *chatBackend) reloadContext(ask func(string) string) (notices, roots []string, err error) {
	b.envMu.Lock()
	notices, roots, err = b.e.reloadContext(ask)
	b.envMu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	b.publishMemoryGuard()
	return notices, roots, nil
}

// Reload rediscovers skills and project context, then swaps the system
// prompt and skill read roots into the live session. ask is the trust
// prompt (nil skips untrusted content).
func (b *chatBackend) Reload(s *core.Session, ask func(string) string) ([]string, error) {
	notices, roots, err := b.reloadContext(ask)
	if err != nil {
		return nil, err
	}
	s.SetReadRoots(roots)
	s.SetProfileSkills(b.e.policy.ProfileSkills, b.e.policy.InheritedSkills) // the chain may have changed
	s.SetProfileMemory(b.e.policy.ProfileMemory)                             // memory may have turned on or off
	b.e.rewireScenario(s)                                                    // before SetSystem: the tools count in its overhead
	files := contextFilesMeta(b.e.pc.files)
	meta := b.e.reloadMeta(map[string]any{"context_files": files, "skills": b.e.skillList})
	if err := s.SetSystem(b.e.pc.system, meta); err != nil {
		return notices, err
	}
	return notices, nil
}

// Shell runs the owner's ! command in the project root with the owner's own
// environment: unlike the agent's shell tool, the owner typed it. The chat
// redacts its output before showing or sending it.
func (b *chatBackend) Shell(ctx context.Context, command string, out io.Writer) (int, error) {
	return tools.RunShell(ctx, b.e.root, command, os.Environ(), out)
}

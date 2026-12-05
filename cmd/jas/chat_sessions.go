package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/sessions"
	"github.com/jasonli0226/jas-agent/settings"
	"github.com/jasonli0226/jas-agent/tasks"
	"github.com/jasonli0226/jas-agent/tui"
)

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
	return newProvider(b.e.home, baseURL, key, providers.CacheMode(b.e.cfg.PromptCache), b.e.red.Redact, nil), nil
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
		Inject: injectTasks(tk), LoopStop: true,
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

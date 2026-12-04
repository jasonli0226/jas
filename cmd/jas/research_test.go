package main

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/internal/testutil"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/settings"
	"github.com/jasonli0226/jas-agent/tasks"
	"github.com/jasonli0226/jas-agent/tui"
)

// recordUI records the event types a chat UI is shown.
type recordUI struct {
	mu     sync.Mutex
	events []string
}

func (*recordUI) Text(string)      {}
func (*recordUI) Reasoning(string) {}
func (u *recordUI) Event(typ string, _ any) {
	u.mu.Lock()
	defer u.mu.Unlock()
	u.events = append(u.events, typ)
}

func (u *recordUI) types() []string {
	u.mu.Lock()
	defer u.mu.Unlock()
	return slices.Clone(u.events)
}

// testGate is the chat's gate as the tui builds it, prompting nowhere.
func testGate() *tui.Gate {
	return tui.NewGate(core.ShellOnly, false, nil, func(tea.Msg) {})
}

// openResearcher builds researcher 1 through b's factory, logging under dir.
func openResearcher(t *testing.T, b *chatBackend, dir string) tasks.Researcher {
	t.Helper()
	f := b.researchFactory(b.e.provider, func() string { return "m" }, testGate())
	if f == nil {
		t.Fatal("no researcher factory for the chat's gate")
	}
	r, err := f(tasks.ResearchSpec{ID: 1, EventsPath: filepath.Join(dir, "1.events.jsonl")})
	assert.NoErr(t, err)
	return r
}

func toolNames(reg *core.Registry) []string {
	var names []string
	for _, s := range reg.Specs() {
		names = append(names, s.Name)
	}
	slices.Sort(names)
	return names
}

// waitTask waits until task id has ended and its finish event is logged:
// the state flips before the event is written, so the poll ends in
// WaitFinished (the event is what the caller reads from the log next).
func waitTask(t *testing.T, m *tasks.Manager, id int) tasks.Task {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, _ := m.Get(id)
		if got.State != tasks.StateRunning && got.State != tasks.StateWaiting {
			m.WaitFinished(id)
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %d still running", id)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestChatSession_HasResearchTool(t *testing.T) {
	b := &chatBackend{e: testEnv(t)}
	live, err := b.NewSession("m", core.NewQuietUI(), testGate())
	assert.NoErr(t, err)
	t.Cleanup(func() { _ = live.Close("ok", 0) })
	if _, ok := live.Session.Executor().Reg.Get("task_research"); !ok {
		t.Error("chat session has no task_research tool")
	}
}

// A gate without ForTask (no chat to park prompts in) turns researchers off.
func TestResearchFactory_NilWithoutTaskGate(t *testing.T) {
	b := &chatBackend{e: testEnv(t)}
	if b.researchFactory(b.e.provider, func() string { return "m" }, core.AllowAll{}) != nil {
		t.Fatal("researcher factory built for a gate without ForTask")
	}
	live, err := b.NewSession("m", core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	t.Cleanup(func() { _ = live.Close("ok", 0) })
	if _, ok := live.Session.Executor().Reg.Get("task_research"); ok {
		t.Error("task_research registered without researchers")
	}
}

func TestResearchFactory_Tools(t *testing.T) {
	for _, tc := range []struct {
		web  bool
		want []string
	}{
		{false, []string{"grep", "ls", "read", "shell"}},
		{true, []string{"grep", "ls", "read", "shell", "web_fetch", "web_search"}},
	} {
		e := testEnv(t)
		e.cfg.WebTools = tc.web
		b := &chatBackend{e: e}
		r := openResearcher(t, b, t.TempDir())
		got := toolNames(r.Session.Executor().Reg)
		assert.NoErr(t, r.Close("ok", 0))
		if !slices.Equal(got, tc.want) {
			t.Errorf("web_tools=%v: tools %v, want %v", tc.web, got, tc.want)
		}
	}
}

func TestResearchFactory_SessionConfig(t *testing.T) {
	url, bodies := testutil.FakeOpenAI(t, []fake.Turn{{Text: "report"}})
	e := testEnv(t)
	e.cfg.BaseURL = url
	b := &chatBackend{e: e}
	prov, err := b.provider(e.cfg.Provider, url)
	assert.NoErr(t, err)
	f := b.researchFactory(prov, func() string { return "m" }, testGate())
	dir := t.TempDir()
	r, err := f(tasks.ResearchSpec{ID: 3, EventsPath: filepath.Join(dir, "3.events.jsonl")})
	assert.NoErr(t, err)
	res, err := r.Session.Send(context.Background(), "q")
	assert.NoErr(t, err)
	assert.Eq(t, res.Final, "report")
	assert.NoErr(t, r.Close(res.Status, res.Code))

	reqs := bodies()
	assert.Eq(t, len(reqs), 1)
	assert.Contains(t, string(reqs[0]), "You are a background researcher started from the owner")
	x := r.Session.Executor()
	if x.WriteGuard != nil || x.WritePrecheck != nil {
		t.Error("researcher has a memory write guard")
	}
	// Close closed the log: the events file ends with session_ended and
	// can be opened again (it is unlocked).
	evs := testutil.ReadEvents(t, filepath.Join(dir, "3.events.jsonl"))
	assert.Eq(t, evs[len(evs)-1]["type"], any(core.EvSessionEnded))
	l, err := core.OpenEventLog(filepath.Join(dir, "3.events.jsonl"), nil, nil)
	assert.NoErr(t, err)
	assert.NoErr(t, l.Close())
}

func TestResearchFactory_OwnLogNotForwarded(t *testing.T) {
	url, _ := testutil.FakeOpenAI(t, []fake.Turn{
		{Calls: []fake.Call{{Name: "read", Args: `{"path":"notes.txt"}`}}},
		{Text: "the notes say hi"},
	})
	e := testEnv(t)
	e.cfg.BaseURL = url
	assert.NoErr(t, os.WriteFile(filepath.Join(e.root, "notes.txt"), []byte("hi\n"), 0o600))
	b := &chatBackend{e: e}
	ui := &recordUI{}
	live, err := b.NewSession("m", ui, testGate())
	assert.NoErr(t, err)
	task, err := live.Tasks.StartResearch("what do the notes say?", "owner")
	assert.NoErr(t, err)
	got := waitTask(t, live.Tasks, task.ID)
	assert.Eq(t, got.State, tasks.StateDone)
	assert.NoErr(t, live.Close("ok", 0))

	own := filepath.Join(filepath.Dir(live.Path), tasksDir, "1.events.jsonl")
	calls := eventsOf(t, own, core.EvToolStarted)
	assert.Eq(t, len(calls), 1)
	assert.Eq(t, calls[0]["tool"], any("read"))
	for _, typ := range ui.types() {
		if typ == core.EvToolStarted || typ == core.EvToolResult {
			t.Errorf("chat UI was shown the researcher's %s", typ)
		}
	}
	assert.Eq(t, len(eventsOf(t, live.Path, core.EvToolStarted)), 0)
	assert.Eq(t, len(eventsOf(t, live.Path, core.EvTaskFinished)), 1)
	report, err := os.ReadFile(filepath.Join(filepath.Dir(live.Path), tasksDir, "1.md"))
	assert.NoErr(t, err)
	assert.Eq(t, string(report), "the notes say hi")
}

func TestResearchFactory_DenyFloor(t *testing.T) {
	const call = `{"path":"~/.jas/auth.json"}`
	url, _ := testutil.FakeOpenAI(t, []fake.Turn{
		{Calls: []fake.Call{{Name: "read", Args: call}}}, {Text: "main done"},
		{Calls: []fake.Call{{Name: "read", Args: call}}}, {Text: "research done"},
	})
	e := testEnv(t)
	e.cfg.BaseURL = url
	// The project is the home directory, so confinement lets the path
	// through and only the deny floor refuses it.
	t.Setenv("HOME", e.root)
	t.Setenv("USERPROFILE", e.root)
	assert.NoErr(t, os.MkdirAll(filepath.Join(e.root, ".jas"), 0o700))
	assert.NoErr(t, os.WriteFile(filepath.Join(e.root, ".jas", "auth.json"), []byte(`{"k":"secret"}`), 0o600))
	b := &chatBackend{e: e}
	live, err := b.NewSession("m", core.NewQuietUI(), testGate())
	assert.NoErr(t, err)
	_, err = live.Session.Send(context.Background(), "read it")
	assert.NoErr(t, err)
	task, err := live.Tasks.StartResearch("read it", "owner")
	assert.NoErr(t, err)
	waitTask(t, live.Tasks, task.ID)
	assert.NoErr(t, live.Close("ok", 0))

	main := eventsOf(t, live.Path, core.EvToolResult)
	own := eventsOf(t, filepath.Join(filepath.Dir(live.Path), tasksDir, "1.events.jsonl"), core.EvToolResult)
	assert.Eq(t, len(main), 1)
	assert.Eq(t, len(own), 1)
	assert.Contains(t, main[0]["output"].(string), "denied")
	assert.Eq(t, own[0]["status"], main[0]["status"])
	assert.Eq(t, own[0]["output"], main[0]["output"])
	assert.NotContains(t, own[0]["output"].(string), "secret")
}

// A researcher started after /model runs on the chat's current model.
func TestResearchFactory_FollowsModelSwitch(t *testing.T) {
	url, bodies := testutil.FakeOpenAI(t, []fake.Turn{{Text: "report"}})
	e := testEnv(t)
	e.cfg.BaseURL = url
	b := &chatBackend{e: e}
	live, err := b.NewSession("m", core.NewQuietUI(), testGate())
	assert.NoErr(t, err)
	assert.NoErr(t, live.Session.SetModel("m2"))
	task, err := live.Tasks.StartResearch("q", "owner")
	assert.NoErr(t, err)
	waitTask(t, live.Tasks, task.ID)
	assert.NoErr(t, live.Close("ok", 0))

	reqs := bodies()
	assert.Eq(t, len(reqs), 1)
	assert.Contains(t, string(reqs[0]), `"model":"m2"`)
}

func TestResearchPool_WeighsCachedTokens(t *testing.T) {
	p := researchPool(0.1)
	r, err := p.Reserve(1)
	assert.NoErr(t, err)
	r.SettleUsage(providers.Usage{PromptTokens: 1000, CachedTokens: 1000, CompletionTokens: 10})
	assert.Eq(t, p.Used(), 110)
}

// The factory runs on a researcher's starter (a tool call or /bg) while
// /reload, /profile or /settings rewrites env on the chat's command
// goroutine: -race fails if they share fields unguarded.
func TestResearchFactory_NoRaceWithReload(t *testing.T) {
	e := testEnv(t)
	e.flags = map[string]string{"model": "m", "base_url": "http://x/v1"} // settings writes rebuild cfg from flags and layers
	b := &chatBackend{e: e}
	f := b.researchFactory(e.provider, func() string { return "m" }, testGate())
	dir := t.TempDir()
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range 50 {
			r, err := f(tasks.ResearchSpec{ID: i, EventsPath: filepath.Join(dir, strconv.Itoa(i)+".events.jsonl")})
			if err != nil {
				t.Error(err)
				return
			}
			_ = r.Close("ok", 0)
		}
	}()
	for range 10 {
		_, _, err := b.reloadContext(nil)
		assert.NoErr(t, err)
		assert.NoErr(t, b.changeSetting(settings.ScopeGlobal, func(f settings.File) (settings.File, error) { return f, nil }))
	}
	<-done
}

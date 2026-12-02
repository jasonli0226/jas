//go:build unix

package tasks

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/tools"
)

// factory records what the manager gave it and what it was asked to close.
type factory struct {
	prov   *fake.Provider
	tokens *core.TokenPool
	opts   func(*core.SessionConfig)

	mu     sync.Mutex
	spec   ResearchSpec
	closed []string
}

func (f *factory) build(spec ResearchSpec) (Researcher, error) {
	f.mu.Lock()
	f.spec = spec
	f.mu.Unlock()
	log, err := core.OpenEventLog(spec.EventsPath, nil, nil)
	if err != nil {
		return Researcher{}, err
	}
	ex := &core.Executor{
		Reg: core.NewRegistry(tools.ReadOnly()...), Policy: core.ExecPolicy{Root: "."},
		Gate: core.AllowAll{}, Log: log,
	}
	c := core.SessionConfig{
		Provider: f.prov, Model: "m", System: "research", Exec: ex, Log: log,
		UI: core.NewQuietUI(), MaxTurns: 10, Tokens: f.tokens, WrapUp: true,
	}
	if f.opts != nil {
		f.opts(&c)
	}
	sess, err := core.NewSession(c)
	if err != nil {
		return Researcher{}, err
	}
	return Researcher{Session: sess, Close: func(status string, code int) error {
		f.mu.Lock()
		f.closed = append(f.closed, status)
		f.mu.Unlock()
		err := sess.Close(status, code)
		_ = log.Close()
		return err
	}}, nil
}

func (f *factory) waiting() func(bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.spec.Waiting
}

func (f *factory) closes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.closed...)
}

func researchManager(t *testing.T, f *factory, mutate ...func(*Config)) (*Manager, *memLog) {
	t.Helper()
	return newManager(t, append([]func(*Config){func(c *Config) { c.Research = f.build }}, mutate...)...)
}

// A researcher's delivered report carries the untrusted-data note too.
func TestResearch_ResultNotesUntrusted(t *testing.T) {
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Text: "findings"}}}}
	m, log := researchManager(t, f)
	_, err := m.StartResearch("look", "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	fin := finished(t, log, 0)
	assert.Contains(t, fin.Result, UntrustedNote)
	assert.Contains(t, fin.Result, "findings")
}

func TestResearch_DoneReportHeldOnce(t *testing.T) {
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Text: "REPORT: x", Usage: providers.Usage{PromptTokens: 11, CompletionTokens: 7}}}}}
	m, log := researchManager(t, f)
	task, err := m.StartResearch("map the auth flow\nand its tests", "agent")
	assert.NoErr(t, err)
	assert.Eq(t, task.Kind, "research")
	assert.Eq(t, task.LogPath, f.spec.EventsPath[:strings.LastIndex(f.spec.EventsPath, "/")+1]+"1.md")
	waitIdle(t, m, 5*time.Second)

	assert.Eq(t, log.all()[0].typ, core.EvTaskStarted)
	assert.Eq(t, log.all()[0].data.(core.TaskStarted), core.TaskStarted{ID: 1, Kind: "research", Label: "map the auth flow", By: "agent", Log: task.LogPath})
	fin := finished(t, log, 0)
	assert.Eq(t, fin.State, "done")
	assert.Eq(t, fin.InTokens, 11)
	assert.Eq(t, fin.OutTokens, 7)
	b, err := os.ReadFile(task.LogPath)
	assert.NoErr(t, err)
	assert.Contains(t, string(b), "REPORT: x")
	assert.Eq(t, strings.Join(f.closes(), ","), "ok")

	text, ids := m.Deliver("message")
	assert.Contains(t, text, "[background task #1 finished: research")
	assert.Contains(t, text, "REPORT: x")
	assert.Eq(t, text, fin.Result)
	assert.Eq(t, len(ids), 1)
	text, _ = m.Deliver("message")
	assert.Eq(t, text, "")
}

func TestResearch_LabelFirstLineRedacted(t *testing.T) {
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Text: "ok"}}}}
	m, log := researchManager(t, f, func(c *Config) {
		c.Redact = func(s string) string { return strings.ReplaceAll(s, "hunter2-label", "[REDACTED:exact]") }
	})
	task, err := m.StartResearch("\n  find hunter2-label usage\nmore", "owner")
	assert.NoErr(t, err)
	assert.Eq(t, task.Label, "find [REDACTED:exact] usage")
	waitIdle(t, m, 5*time.Second)
	assert.Eq(t, log.of(core.EvTaskStarted)[0].(core.TaskStarted).Label, "find [REDACTED:exact] usage")
}

func TestResearch_TokensFailedKeepsLastText(t *testing.T) {
	f := &factory{
		prov: &fake.Provider{Turns: []fake.Turn{{
			Text: "partial findings", Calls: []fake.Call{{Name: "nope", Args: "{}"}},
			Usage: providers.Usage{PromptTokens: 400, CompletionTokens: 10},
		}}},
		tokens: core.NewTokenPool("researcher", 600, nil),
	}
	m, log := researchManager(t, f)
	_, err := m.StartResearch("look around", "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	fin := finished(t, log, 0)
	assert.Eq(t, fin.State, "failed")
	assert.Eq(t, fin.Reason, "tokens")
	assert.Contains(t, fin.Result, "partial findings")
	text, ids := m.Deliver("inject")
	assert.Contains(t, text, "partial findings")
	assert.Eq(t, len(ids), 1)
	text, _ = m.Deliver("inject")
	assert.Eq(t, text, "")
}

func TestResearch_StopWhileRunning(t *testing.T) {
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Block: true}}}}
	m, log := researchManager(t, f)
	_, err := m.StartResearch("wait", "owner")
	assert.NoErr(t, err)
	assert.NoErr(t, m.Stop(1))
	waitIdle(t, m, 5*time.Second)
	got, _ := m.Get(1)
	assert.Eq(t, got.State, StateStopped)
	assert.Eq(t, finished(t, log, 0).State, "stopped")
	assert.Eq(t, strings.Join(f.closes(), ","), "interrupted")
}

func TestResearch_WaitingCountsAsRunning(t *testing.T) {
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Block: true}}}}
	m, _ := researchManager(t, f)
	_, err := m.StartResearch("wait", "owner")
	assert.NoErr(t, err)
	f.waiting()(true)
	got, _ := m.Get(1)
	assert.Eq(t, got.State, StateWaiting)
	assert.Eq(t, m.Running(), 1)
	assert.Contains(t, StatusLine(got), "waiting")
	f.waiting()(false)
	got, _ = m.Get(1)
	assert.Eq(t, got.State, StateRunning)
	f.waiting()(true)
	assert.NoErr(t, m.Stop(1))
	waitIdle(t, m, 5*time.Second)
	got, _ = m.Get(1)
	assert.Eq(t, got.State, StateStopped)
	f.waiting()(false) // after the end: no effect
	got, _ = m.Get(1)
	assert.Eq(t, got.State, StateStopped)
}

func TestResearch_LimitShared(t *testing.T) {
	f := &factory{prov: &fake.Provider{}}
	m, _ := researchManager(t, f)
	for range MaxRunning {
		_, err := m.StartShell("sleep 30", 0, "agent")
		assert.NoErr(t, err)
	}
	_, err := m.StartResearch("more", "agent")
	assert.Eq(t, err, ErrLimit)
}

func TestResearch_NoFactory(t *testing.T) {
	m, _ := newManager(t)
	_, err := m.StartResearch("x", "agent")
	assert.Eq(t, err, ErrNoResearch)
}

func TestResearch_OutputWhileRunning(t *testing.T) {
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Block: true}}}}
	m, _ := researchManager(t, f)
	_, err := m.StartResearch("wait", "owner")
	assert.NoErr(t, err)
	out, err := m.Output(1, -1, 0)
	assert.NoErr(t, err)
	assert.Eq(t, out, "task #1 is still researching")
}

func TestResearch_Steer(t *testing.T) {
	released := make(chan struct{})
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{
		{Text: "working", Calls: []fake.Call{{Name: "nope", Args: "{}"}}, OnEmit: func() { <-released }},
		{Text: "REPORT"},
	}}}
	m, _ := researchManager(t, f)
	_, err := m.StartResearch("go", "owner")
	assert.NoErr(t, err)
	assert.NoErr(t, m.Steer(1, "focus on X"))
	close(released)
	waitIdle(t, m, 5*time.Second)
	var found bool
	for _, msg := range f.prov.Requests[len(f.prov.Requests)-1].Messages {
		for _, b := range msg.Content {
			found = found || strings.Contains(b.Text, "focus on X")
		}
	}
	assert.Eq(t, found, true)

	assert.Eq(t, m.Steer(9, "x"), ErrUnknown)
	_, err = m.StartShell("sleep 30", 0, "agent")
	assert.NoErr(t, err)
	err = m.Steer(2, "x")
	if err == nil || !strings.Contains(err.Error(), "not a running researcher") {
		t.Fatalf("Steer on a shell task: %v", err)
	}
}

func TestResearch_CutResultNamesOffset(t *testing.T) {
	const limit = 100
	report := "\n\n" + strings.Repeat("a", limit) + "REST"
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Text: report}}}}
	m, log := researchManager(t, f, func(c *Config) { c.Policy.MaxOutput = limit })
	_, err := m.StartResearch("long", "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	fin := finished(t, log, 0)
	assert.Contains(t, fin.Result, "[… rest in task_output 1 from offset 102]")
	assert.Contains(t, fin.Result, strings.Repeat("a", limit))
	assert.NotContains(t, fin.Result, "REST")
	rest, err := m.Output(1, 102, limit)
	assert.NoErr(t, err)
	assert.Eq(t, rest, "REST")
}

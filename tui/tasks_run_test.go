package tui

import (
	"io"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/internal/testutil"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/tasks"
)

const heldTaskText = "[background task #1 finished: shell `make` · done · exit 0 · 1s]\n" + tasks.UntrustedNote + "\n(no output)"

// lastUserText is the text of a request's last message.
func lastUserText(req providers.Request) string {
	var sb strings.Builder
	for _, b := range req.Messages[len(req.Messages)-1].Content {
		sb.WriteString(b.Text)
	}
	return sb.String()
}

// taskEvents returns the events of type typ in the session log at path.
func taskEvents(t *testing.T, path, typ string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, ev := range testutil.ReadEvents(t, path) {
		if ev["type"] == typ {
			out = append(out, ev)
		}
	}
	return out
}

// runTask starts command on m and waits until its result is held.
func runTask(t *testing.T, m *tasks.Manager, command string) {
	task, err := m.StartShell(command, 0, "owner")
	if err != nil {
		t.Errorf("start task: %v", err)
		return
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if got, _ := m.Get(task.ID); got.State != tasks.StateRunning {
			return
		}
		if time.Now().After(deadline) {
			t.Errorf("task %d still running", task.ID)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestRun_HeldResultPrependedToNextMessage(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "a"}, fake.Turn{Text: "b"})
	b.tasks = true
	b.delivery = deliveryNever // the prepend path; the prompt is deliver_test's
	b.pending = []core.PendingTask{{ID: 1, Text: heldTaskText}}
	c := newTestChat(t, b)
	c.submit("hello")
	c.pump()
	c.submit("again")
	c.pump()

	assert.Eq(t, len(b.prov.Requests), 2)
	first := lastUserText(b.prov.Requests[0])
	assert.Eq(t, strings.HasPrefix(first, "[background task #1 finished"), true)
	assert.Eq(t, strings.HasSuffix(first, "hello"), true)
	assert.Eq(t, first, heldTaskText+"\n\nhello")
	assert.Eq(t, lastUserText(b.prov.Requests[1]), "again")
	del := taskEvents(t, c.m.live.Path, core.EvTaskDelivered)
	assert.Eq(t, len(del), 1)
	assert.Eq(t, del[0]["via"], any("message"))
	// The transcript shows what the owner typed, not the held result.
	assert.NotContains(t, c.printedText(), "background task #1")
}

func TestRun_FinishedDuringLastRequestGoesToNextMessage(t *testing.T) {
	var mgr atomic.Pointer[tasks.Manager]
	b := newTestBackend(t,
		fake.Turn{Calls: []fake.Call{{Name: "ls", Args: `{}`}}},
		fake.Turn{Text: "a", OnEmit: func() { runTask(t, mgr.Load(), "echo hi") }},
		fake.Turn{Text: "b"},
		fake.Turn{Text: "c"},
	)
	b.tasks = true
	b.delivery = deliveryNever // delivery prompts never fire mid-run; this is the inject path
	c := newTestChat(t, b)
	mgr.Store(c.m.live.Tasks)
	c.submit("one")
	c.pump()
	assert.Eq(t, len(taskEvents(t, c.m.live.Path, core.EvInjected)), 0)

	c.submit("two")
	c.pump()
	c.submit("three")
	c.pump()
	assert.Eq(t, len(b.prov.Requests), 4)
	second := lastUserText(b.prov.Requests[2])
	assert.Eq(t, strings.HasPrefix(second, "[background task #1 finished: shell `echo hi`"), true)
	assert.Eq(t, strings.HasSuffix(second, "\n\ntwo"), true)
	assert.Eq(t, lastUserText(b.prov.Requests[3]), "three")
	assert.Eq(t, len(taskEvents(t, c.m.live.Path, core.EvTaskDelivered)), 1)
}

// exitedProgram returns a Bubble Tea program that has already run and
// exited, as the chat's is when shutdown runs.
func exitedProgram(t *testing.T) *tea.Program {
	t.Helper()
	p := tea.NewProgram(quitModel{}, tea.WithInput(nil), tea.WithOutput(io.Discard))
	if _, err := p.Run(); err != nil {
		t.Fatalf("program: %v", err)
	}
	return p
}

type quitModel struct{}

func (quitModel) Init() tea.Cmd                         { return tea.Quit }
func (m quitModel) Update(tea.Msg) (tea.Model, tea.Cmd) { return m, nil }
func (quitModel) View() tea.View                        { return tea.NewView("") }

// shutdown stops a running task, whose task_finished reaches the bridge after
// the program stopped reading; the program's Send drops it instead of
// blocking.
func TestShutdown_TaskEventAfterExitDoesNotHang(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sleep")
	}
	b := newTestBackend(t)
	b.tasks = true
	p := exitedProgram(t)
	var exited atomic.Bool
	c := &testChat{t: t, b: b, msgs: make(chan tea.Msg, 1024), now: t0}
	o := Options{Model: "m", Root: b.root, Now: func() time.Time { return c.now }}
	c.m = New(b, o)
	c.m.send = func(msg tea.Msg) {
		if exited.Load() {
			p.Send(msg)
			return
		}
		c.msgs <- msg
	}
	c.run(c.m.Init())
	if c.m.live == nil || c.m.live.Tasks == nil {
		t.Fatal("no session with tasks opened")
	}
	_, err := c.m.live.Tasks.StartShell("sleep 300", 0, "owner")
	assert.NoErr(t, err)
	exited.Store(true)

	done := make(chan error, 1)
	go func() { done <- c.shutdown() }()
	select {
	case err := <-done:
		assert.NoErr(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("shutdown hung on a task event after the program exited")
	}
	fin := taskEvents(t, c.m.live.Path, core.EvTaskFinished)
	assert.Eq(t, len(fin), 1)
	assert.Eq(t, fin[0]["state"], any("stopped"))
}

func TestResume_PendingTaskCarriedByFirstMessage(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "a"}, fake.Turn{Text: "b"})
	b.tasks = true
	b.delivery = deliveryNever // the prepend path; the prompt is deliver_test's
	c := newTestChat(t, b)
	c.submit("first")
	c.pump()
	runTask(t, c.m.live.Tasks, "echo hi")
	path := c.m.live.Path
	assert.NoErr(t, c.shutdown())

	c2 := newTestChatOpts(t, b, Options{Continue: true})
	assert.Eq(t, c2.m.live.Path, path)
	c2.submit("hello")
	c2.pump()
	got := lastUserText(b.prov.Requests[len(b.prov.Requests)-1])
	assert.Eq(t, strings.HasPrefix(got, "[background task #1 finished: shell `echo hi`"), true)
	assert.Eq(t, strings.HasSuffix(got, "\n\nhello"), true)
}

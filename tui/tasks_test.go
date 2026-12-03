package tui

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/tasks"
	"github.com/jasonli0226/jas-agent/tools"
)

func newTasksChat(t *testing.T) *testChat {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX shell")
	}
	b := newTestBackend(t)
	b.tasks = true
	c := newTestChat(t, b)
	t.Cleanup(func() { c.m.live.Tasks.StopAll() })
	return c
}

func (c *testChat) waitTask(id int, want string) {
	c.t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if tk, ok := c.m.live.Tasks.Get(id); ok && string(tk.State) == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.t.Fatalf("task %d never reached %s", id, want)
}

func TestTranscript_TaskLines(t *testing.T) {
	var tr Transcript
	line := func(typ string, data map[string]any) string {
		got := plain(tr.Event(typ, data, t0))
		assert.Eq(t, len(got), 1)
		return got[0]
	}
	assert.Eq(t, line("task_started", map[string]any{"task_id": 1, "label": "npm run dev", "by": "agent"}), "▸ shell#1 started: npm run dev")
	assert.Eq(t, line("task_started", map[string]any{"task_id": 1, "label": "a\x1b[31mb", "by": "owner"}), `▸ shell#1 started: a\x1b[31mb (you)`)
	fin := func(state string, code any, ms int) map[string]any {
		return map[string]any{"task_id": 1, "state": state, "exit_code": code, "duration_ms": ms}
	}
	assert.Eq(t, line("task_finished", fin("done", 0, 12000)), "✓ shell#1 done (12s) — /tasks 1 to view")
	assert.Eq(t, line("task_finished", fin("failed", 1, 12000)), "✗ shell#1 exit 1 (12s) — /tasks 1 to view")
	assert.Eq(t, line("task_finished", fin("stopped", nil, 3000)), "■ shell#1 stopped (3s)")
	// A synthesized stop (replay's stopRunningTasks) has no duration: the
	// event payload carries no start time, so no (0s) parenthetical.
	assert.Eq(t, line("task_finished", fin("stopped", nil, 0)), "■ shell#1 stopped")
	assert.Eq(t, line("task_finished", fin("timed_out", nil, 1800000)), "✗ shell#1 timed out (30m0s) — /tasks 1 to view")
	assert.Eq(t, line("task_delivered", map[string]any{"task_id": 1, "via": "message"}), "(task #1 result sent to the agent)")
}

func TestStatus_TasksCount(t *testing.T) {
	s := statusInfo{Model: "glm", Level: core.ShellOnly, Root: "/x/jas", Queued: 1}
	assert.Eq(t, ansi.Strip(s.Render(0)), "glm · shell · 0% · ↑0 ↓0 · jas · 1 queued")
	s.Tasks = 2
	assert.Eq(t, ansi.Strip(s.Render(0)), "glm · shell · 0% · ↑0 ↓0 · jas · 1 queued · 2 tasks")
	s.Tasks = 1
	assert.Contains(t, ansi.Strip(s.Render(0)), "· 1 task")
	assert.NotContains(t, ansi.Strip(s.Render(0)), "tasks")
	s.Tasks = 0
	assert.NotContains(t, ansi.Strip(s.Render(0)), "task")
}

func TestBg_StartsOwnerShellJob(t *testing.T) {
	c := newTasksChat(t)
	c.typeText("/bg ! sleep 1")
	_, cmd := c.m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	// Nothing started inside Update: the start is the returned Cmd.
	assert.Eq(t, len(c.m.live.Tasks.List()), 0)
	c.run(cmd)
	list := c.m.live.Tasks.List()
	assert.Eq(t, len(list), 1)
	assert.Eq(t, list[0].By, "owner")
	assert.Eq(t, list[0].Label, "sleep 1")
}

func TestBg_ErrorPrinted(t *testing.T) {
	c := newTasksChat(t)
	for range 20 {
		c.submit("/bg ! sleep 30")
	}
	assert.Contains(t, c.printedText(), "background tasks are already running")
}

func TestBg_WithoutBangHints(t *testing.T) {
	c := newTasksChat(t)
	c.submit("/bg")
	assert.Eq(t, c.m.hint, "/bg <question> starts a researcher · /bg ! <command> a shell job")
	assert.Eq(t, len(c.m.live.Tasks.List()), 0)
	c.submit("/bg ! ")
	assert.Eq(t, len(c.m.live.Tasks.List()), 0)
}

func TestTasks_ListOutputStop(t *testing.T) {
	c := newTasksChat(t)
	c.submit("/tasks")
	assert.Contains(t, c.printedText(), "no background tasks")
	c.submit("/bg ! echo hello-task; sleep 30")
	c.submit("/tasks")
	assert.Contains(t, c.printedText(), "#1 shell running")
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if out, _ := c.m.live.Tasks.Output(1, -1, 100); out != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	c.submit("/tasks 1")
	assert.Contains(t, c.printedText(), "hello-task")
	c.submit("/tasks stop 1")
	c.waitTask(1, "stopped")
}

// startSleeper starts one running owner job and returns once it is listed.
func (c *testChat) startSleeper() {
	c.t.Helper()
	c.submit("/bg ! sleep 30")
	assert.Eq(c.t, c.m.live.Tasks.Running(), 1)
}

func (c *testChat) assertAsk(want string) {
	c.t.Helper()
	if c.m.ask == nil {
		c.t.Fatal("no question open")
	}
	assert.Eq(c.t, c.m.ask.prompt, want)
}

func TestQuit_AsksWithRunningTasks(t *testing.T) {
	c := newTasksChat(t)
	c.startSleeper()
	c.submit("/quit")
	c.assertAsk("1 task running — stop them and quit? [y/N]")
	c.submit("n")
	assert.Eq(t, c.m.quitting, false)
	assert.Eq(t, c.m.live.Tasks.Running(), 1)
	assert.Contains(t, c.printedText(), "kept running; nothing changed")

	c.submit("/quit")
	c.submit("y")
	assert.Eq(t, c.m.quitting, true)
	c.waitTask(1, "stopped")
}

func TestNew_AsksWithRunningTasks(t *testing.T) {
	c := newTasksChat(t)
	c.startSleeper()
	c.submit("/new")
	c.assertAsk("1 task running — stop them and start a new conversation? [y/N]")
	c.submit("n")
	assert.Eq(t, c.m.reloading, false)
	assert.Eq(t, c.m.live.Tasks.Running(), 1)
	c.submit("/new")
	c.submit("y")
	assert.Eq(t, c.m.reloading, true)
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(newContextMsg); return ok })
}

func TestResume_AsksWithRunningTasks(t *testing.T) {
	c := newTasksChat(t)
	c.m.picker = nil
	c.startSleeper()
	picked := ""
	c.m.openPicker("resume", []pickItem{{label: "x", value: "p"}}, func(p string) tea.Cmd {
		return c.m.confirmStopTasks("resume another session", func() tea.Cmd { picked = p; return nil })
	})
	c.key("enter")
	c.assertAsk("1 task running — stop them and resume another session? [y/N]")
	c.submit("n")
	assert.Eq(t, picked, "")
	c.m.openPicker("resume", []pickItem{{label: "x", value: "p"}}, func(p string) tea.Cmd {
		return c.m.confirmStopTasks("resume another session", func() tea.Cmd { picked = p; return nil })
	})
	c.key("enter")
	c.submit("y")
	assert.Eq(t, picked, "p")
}

func TestProfile_AsksWithRunningTasks(t *testing.T) {
	b := newTestBackend(t)
	b.tasks = true
	b.profiles = []string{"default", "ds"}
	c := newTestChat(t, b)
	t.Cleanup(func() { c.m.live.Tasks.StopAll() })
	c.startSleeper()
	c.submit("/profile ds")
	c.assertAsk("1 task running — stop them and switch profile? [y/N]")
	c.submit("n")
	assert.Eq(t, c.m.reloading, false)
}

func TestProfile_ConfirmedSwitchStopsTasks(t *testing.T) {
	b := newTestBackend(t)
	b.tasks = true
	b.profiles = []string{"default", "ds"}
	c := newTestChat(t, b)
	t.Cleanup(func() { c.m.live.Tasks.StopAll() })
	c.startSleeper()
	c.submit("/profile ds")
	c.submit("y")
	c.pumpProfileDone()
	c.waitTask(1, "stopped")
}

func TestProfile_PickerConfirmedSwitchStopsTasks(t *testing.T) {
	b := newTestBackend(t)
	b.tasks = true
	b.profiles = []string{"default", "ds"}
	c := newTestChat(t, b)
	t.Cleanup(func() { c.m.live.Tasks.StopAll() })
	c.startSleeper()
	c.submit("/profile")
	c.key("down")
	c.key("enter")
	c.assertAsk("1 task running — stop them and switch profile? [y/N]")
	c.submit("y")
	c.pumpProfileDone()
	c.waitTask(1, "stopped")
}

func TestBg_DoubleBangRefused(t *testing.T) {
	c := newTasksChat(t)
	c.submit("/bg !! echo local")
	assert.Eq(t, c.m.hint, "/bg !! is not supported; use /bg ! <command>")
	assert.Eq(t, len(c.m.live.Tasks.List()), 0)
}

func TestTranscript_FailedWithoutExitCode(t *testing.T) {
	var tr Transcript
	got := plain(tr.Event("task_finished", map[string]any{"task_id": 1, "state": "failed", "duration_ms": 2000}, t0))
	assert.Eq(t, len(got), 1)
	assert.Eq(t, got[0], "✗ shell#1 failed (2s) — /tasks 1 to view")
}

func TestQuit_NoTasksNoAsk(t *testing.T) {
	c := newTasksChat(t)
	c.submit("/quit")
	assert.Eq(t, c.m.ask == nil, true)
	assert.Eq(t, c.m.quitting, true)
}

func TestCtrlC_HintNamesTasks(t *testing.T) {
	c := newTasksChat(t)
	c.startSleeper()
	c.update(ctrlC())
	assert.Eq(t, c.m.hint, "1 task running — Ctrl-C again stops them and quits")
	c.update(ctrlC())
	assert.Eq(t, c.m.quitting, true)
}

func TestReload_KeepsTasks(t *testing.T) {
	c := newTasksChat(t)
	c.startSleeper()
	c.submit("/reload")
	assert.Eq(t, c.m.ask == nil, true)
	c.pumpAsk() // the test backend's trust question, not a stop-tasks one
	assert.NotContains(t, c.m.ask.prompt, "stop them")
	c.submit("y")
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(reloadDoneMsg); return ok })
	assert.Eq(t, c.m.live.Tasks.Running(), 1)
}

func TestTasks_NoManager(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.submit("/tasks")
	assert.Contains(t, c.printedText(), "no background tasks")
	c.submit("/bg ! x")
	assert.Contains(t, c.m.hint, "unavailable")
}

func TestTranscript_ResearchLines(t *testing.T) {
	var tr Transcript
	line := func(typ string, data map[string]any) string {
		got := plain(tr.Event(typ, data, t0))
		assert.Eq(t, len(got), 1)
		return got[0]
	}
	assert.Eq(t, line("task_started", map[string]any{"task_id": 2, "kind": "research", "label": "how does compaction work", "by": "agent"}), "▸ research#2 started: how does compaction work")
	assert.Eq(t, line("task_finished", map[string]any{"task_id": 2, "kind": "research", "state": "done", "duration_ms": 41000}), "✓ research#2 done (41s) — /tasks 2 to view")
}

func TestTranscript_ResearchFailedReason(t *testing.T) {
	var tr Transcript
	got := plain(tr.Event("task_finished", map[string]any{"task_id": 2, "kind": "research", "state": "failed", "reason": "tokens", "duration_ms": 180000}, t0))
	assert.Eq(t, len(got), 1)
	assert.Eq(t, got[0], "✗ research#2 failed: tokens (3m0s) — /tasks 2 to view")
}

func TestStatus_ResearchTokensAdded(t *testing.T) {
	c := newTasksChat(t)
	c.update(eventMsg{gen: c.m.gen, typ: core.EvTaskFinished, data: map[string]any{
		"task_id": 2, "kind": "research", "state": "done", "in_tokens": 1200, "out_tokens": 300}})
	assert.Eq(t, c.m.usage.in, 1200)
	assert.Eq(t, c.m.usage.out, 300)
}

func TestResume_ResearchTokensNotDoubled(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "hi"}, fake.Turn{Text: "ok"})
	b.tasks = true
	b.delivery = deliveryNever // no delivery prompt: this tests the token math
	first := newTestChat(t, b)
	first.submit("hello")
	first.pump()
	path := first.m.live.Path
	assert.NoErr(t, first.shutdown())

	// Seed a finished researcher into the session's own events log.
	log, err := core.OpenEventLog(path, nil, nil)
	assert.NoErr(t, err)
	assert.NoErr(t, log.Append(core.EvTaskFinished, core.TaskFinished{
		ID: 2, Kind: "research", State: "done", DurationMS: 41000, InTokens: 1200, OutTokens: 300, Result: "found it"}))
	assert.NoErr(t, log.Close())

	c := newTestChatOpts(t, b, Options{Continue: true})
	assert.Eq(t, c.m.live.Path, path)
	// Replayed task lines print, but their token counts do not add: the
	// status starts at zero (only the session's own replayed totals count).
	assert.Eq(t, c.m.usage.in, 0)
	assert.Eq(t, c.m.usage.out, 0)
	// Replay did read the seeded event: its result is still pending.
	c.submit("next")
	c.pump()
	got := lastUserText(b.prov.Requests[len(b.prov.Requests)-1])
	assert.Contains(t, got, "found it")
}

// withResearcher gives the chat a manager whose researchers answer with turn.
func withResearcher(t *testing.T, c *testChat, turn fake.Turn) {
	t.Helper()
	dir := t.TempDir()
	log, err := core.OpenEventLog(filepath.Join(dir, "events.jsonl"), nil, nil)
	assert.NoErr(t, err)
	mgr := tasks.New(tasks.Config{
		Dir: filepath.Join(dir, "tasks"), Policy: core.ExecPolicy{Root: dir}, Log: log, NextID: 1,
		Research: func(spec tasks.ResearchSpec) (tasks.Researcher, error) {
			rlog, err := core.OpenEventLog(spec.EventsPath, nil, nil)
			if err != nil {
				return tasks.Researcher{}, err
			}
			ex := &core.Executor{Reg: core.NewRegistry(tools.ReadOnly()...), Policy: core.ExecPolicy{Root: dir}, Gate: core.AllowAll{}, Log: rlog}
			s, err := core.NewSession(core.SessionConfig{
				Provider: &fake.Provider{Turns: []fake.Turn{turn}}, Model: "m", System: "research", Exec: ex, Log: rlog,
				UI: core.NewQuietUI(), MaxTurns: 10, WrapUp: true,
			})
			if err != nil {
				_ = rlog.Close()
				return tasks.Researcher{}, err
			}
			return tasks.Researcher{Session: s, Close: func(status string, code int) error {
				err := s.Close(status, code)
				_ = rlog.Close()
				return err
			}}, nil
		},
	})
	t.Cleanup(func() {
		mgr.StopAll()
		_ = log.Close()
	})
	c.m.live.Tasks = mgr
}

func TestBg_StartsOwnerResearcher(t *testing.T) {
	c := newTasksChat(t)
	withResearcher(t, c, fake.Turn{Block: true})
	c.typeText("/bg how does X work")
	_, cmd := c.m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	assert.Eq(t, len(c.m.live.Tasks.List()), 0) // the start is the returned Cmd
	c.run(cmd)
	list := c.m.live.Tasks.List()
	assert.Eq(t, len(list), 1)
	assert.Eq(t, list[0].Kind, "research")
	assert.Eq(t, list[0].By, "owner")
	assert.Eq(t, list[0].Label, "how does X work")
}

func TestBg_ResearchUnavailableWithoutFactory(t *testing.T) {
	c := newTasksChat(t)
	c.submit("/bg how does X work")
	assert.Contains(t, c.printedText(), "researchers are unavailable")
}

func TestTasks_ResearchOutputShowsReport(t *testing.T) {
	c := newTasksChat(t)
	withResearcher(t, c, fake.Turn{Text: "# Findings\nthe answer is 42"})
	c.submit("/bg what is it")
	c.waitTask(1, "done")
	c.submit("/tasks 1")
	assert.Contains(t, c.printedText(), "the answer is 42")
}

func TestTasks_ResearchReportLaidOutLikeAssistantText(t *testing.T) {
	c := newTasksChat(t)
	withResearcher(t, c, fake.Turn{Text: "intro\n\n| a | b |\n|---|---|\n| 1 | 2 |"})
	c.submit("/bg table")
	c.waitTask(1, "done")
	c.submit("/tasks 1")
	got := c.printedText()
	assert.Contains(t, got, "intro")
	// A laid-out table drops the separator row and the shell block's dim style.
	assert.NotContains(t, got, "|---|---|")
	assert.NotContains(t, got, dimStyle.Render("intro"))
}

func TestTasks_ResearchReportCapped(t *testing.T) {
	c := newTasksChat(t)
	var long strings.Builder
	for i := range 50 {
		fmt.Fprintf(&long, "line %d\n\n", i)
	}
	withResearcher(t, c, fake.Turn{Text: long.String()})
	c.submit("/bg long")
	c.waitTask(1, "done")
	c.submit("/tasks 1")
	got := c.printedText()
	assert.Contains(t, got, "line 0")
	assert.Contains(t, got, "line 19") // 40 rendered lines: 20 paragraphs and their gaps
	assert.NotContains(t, got, "line 20")
	assert.NotContains(t, got, "task_output") // an agent-only tool
	assert.Contains(t, got, filepath.Join("tasks", "1.md"))
}

func TestTasks_ResearchReportShowsStartOfLongReport(t *testing.T) {
	c := newTasksChat(t)
	var long strings.Builder
	for i := 0; long.Len() <= core.DefaultMaxOutput; i++ {
		fmt.Fprintf(&long, "line %d %s\n\n", i, strings.Repeat("x", 100))
	}
	withResearcher(t, c, fake.Turn{Text: "first finding\n\n" + long.String()})
	c.submit("/bg long")
	c.waitTask(1, "done")
	c.submit("/tasks 1")
	got := c.printedText()
	assert.Contains(t, got, "first finding")
	assert.Contains(t, got, "more lines")
}

func TestStatus_TasksWaiting(t *testing.T) {
	s := statusInfo{Model: "glm", Level: core.ShellOnly, Root: "/x/jas", Tasks: 2, Waiting: 1}
	assert.Contains(t, ansi.Strip(s.Render(0)), "· 2 tasks (1 waiting)")
	s.Waiting = 0
	assert.NotContains(t, ansi.Strip(s.Render(0)), "waiting")
}

// A resume reprints the session's task events as their transcript lines
// (design §153): a task that ran while the session was closed shows its
// start and finish, and one that was still running shows as stopped.
func TestResume_ReprintsTaskLines(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "hi"})
	b.tasks = true
	first := newTestChat(t, b)
	first.submit("hello")
	first.pump()
	first.submit("/bg ! echo hi")
	first.waitTask(1, "done")
	assert.NoErr(t, first.shutdown())

	c := newTestChatOpts(t, b, Options{Continue: true})
	assert.Eq(t, c.m.live.Path, first.m.live.Path)
	got := c.printedText()
	assert.Contains(t, got, "▸ shell#1 started: echo hi (you)")
	assert.Contains(t, got, "✓ shell#1 done (")
	assert.NotContains(t, got, "· thought for") // no side effects on the reprint

	// The finished task's undelivered result offers delivery again
	// (auto_continue_tasks): answer n to keep it held.
	c.submit("n")

	// The manager knows the pre-resume task: /tasks lists it and /tasks 1
	// reads its log, which still exists.
	c.submit("/tasks")
	assert.Contains(t, c.printedText(), "#1 shell done")
	c.submit("/tasks 1")
	assert.Contains(t, c.printedText(), "hi")
}

func TestResume_RunningTaskShowsStopped(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "hi"})
	b.tasks = true
	first := newTestChat(t, b)
	first.submit("hello")
	first.pump()
	first.submit("/bg ! sleep 30")
	assert.NoErr(t, first.shutdown()) // stops the task: task_finished stopped

	c := newTestChatOpts(t, b, Options{Continue: true})
	got := c.printedText()
	assert.Contains(t, got, "▸ shell#1 started: sleep 30 (you)")
	assert.Contains(t, got, "■ shell#1 stopped") // synthesized: no duration known
}

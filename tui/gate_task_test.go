package tui

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/tasks"
	"github.com/jasonli0226/jas-agent/tools"
)

// waitLog records a task gate's waiting callbacks.
type waitLog struct {
	mu    sync.Mutex
	calls []bool
}

func (w *waitLog) waiting(on bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, on)
}

func (w *waitLog) got() []bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]bool(nil), w.calls...)
}

func taskAllowAsync(ctx context.Context, g core.Gate, tl core.Tool, args []byte) chan allowResult {
	ch := make(chan allowResult, 1)
	go func() {
		d, err := g.Allow(ctx, tl, args, nil)
		ch <- allowResult{d, err}
	}()
	return ch
}

func TestTaskGate_CoveredAutoGrants(t *testing.T) {
	g, msgs := newRecordingGate(core.Never)
	var w waitLog
	d, err := g.ForTask(2, w.waiting).Allow(context.Background(), toolNamed(t, "shell"), shellArgs("rm -rf x"), nil)
	assert.NoErr(t, err)
	assert.Eq(t, d, core.AutoGranted)
	assert.Eq(t, len(msgs), 0)
	assert.Eq(t, len(w.got()), 0)
}

func TestTaskGate_SharesAlwaysGrant(t *testing.T) {
	g, msgs := newRecordingGate(core.ShellOnly)
	shell := toolNamed(t, "shell")
	res := taskAllowAsync(context.Background(), g.ForTask(2, nil), shell, shellArgs("go test ./..."))
	a := nextApproval(t, msgs)
	assert.Eq(t, a.task, 2)
	a.reply <- "always"
	assert.Eq(t, (<-res).d, core.Granted)
	assert.Eq(t, g.covered(shell, shellArgs("go test ./core")), true)
}

func TestTaskGate_DoesNotHoldMainSlot(t *testing.T) {
	g, msgs := newRecordingGate(core.ShellOnly)
	shell := toolNamed(t, "shell")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	res := taskAllowAsync(ctx, g.ForTask(2, nil), shell, shellArgs("git log -20"))
	assert.Eq(t, nextApproval(t, msgs).task, 2)
	main := allowAsync(ctx, g, shell, shellArgs("go test"))
	a := nextApproval(t, msgs) // the main prompt is sent while the researcher's waits
	assert.Eq(t, a.task, 0)
	a.reply <- "y"
	assert.Eq(t, (<-main).d, core.Granted)
	cancel()
	<-res
}

func TestTaskGate_PromptNamesTask(t *testing.T) {
	g, msgs := newRecordingGate(core.ShellOnly)
	res := taskAllowAsync(context.Background(), g.ForTask(2, nil), toolNamed(t, "shell"), shellArgs("git log -20"))
	a := nextApproval(t, msgs)
	if !strings.HasPrefix(a.prompt, "[research#2] approve shell: git log -20") {
		t.Fatalf("prompt %q", a.prompt)
	}
	assert.Eq(t, a.prompt, "[research#2] approve shell: git log -20? [y/N/always]")
	a.reply <- "n"
	assert.Eq(t, (<-res).d, core.Denied)
}

func TestTaskGate_WaitingCallbacks(t *testing.T) {
	shell := toolNamed(t, "shell")
	t.Run("reply", func(t *testing.T) {
		g, msgs := newRecordingGate(core.ShellOnly)
		var w waitLog
		res := taskAllowAsync(context.Background(), g.ForTask(2, w.waiting), shell, shellArgs("git log"))
		a := nextApproval(t, msgs)
		eqBools(t, w.got(), []bool{true})
		a.reply <- "y"
		assert.Eq(t, (<-res).d, core.Granted)
		eqBools(t, w.got(), []bool{true, false})
	})
	t.Run("ctx done", func(t *testing.T) {
		g, msgs := newRecordingGate(core.ShellOnly)
		var w waitLog
		ctx, cancel := context.WithCancel(context.Background())
		res := taskAllowAsync(ctx, g.ForTask(2, w.waiting), shell, shellArgs("git log"))
		a := nextApproval(t, msgs)
		eqBools(t, w.got(), []bool{true})
		cancel()
		r := <-res
		assert.Eq(t, r.d, core.Denied)
		eqBools(t, w.got(), []bool{true, false})
		select {
		case m := <-msgs:
			gone, ok := m.(approvalGoneMsg)
			if !ok {
				t.Fatalf("got %T, want approvalGoneMsg", m)
			}
			if gone.reply != a.reply {
				t.Fatal("approvalGoneMsg names another prompt")
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no approvalGoneMsg")
		}
	})
}

// answered is the reply already sent on ch; it fails when none was.
func answered(t *testing.T, ch chan string) string {
	t.Helper()
	select {
	case s := <-ch:
		return s
	default:
		t.Fatal("prompt not answered")
		return ""
	}
}

func eqBools(t *testing.T, got, want []bool) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for i := range got {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}

// researcherApproval is a researcher prompt for task id and its reply channel.
func researcherApproval(id int, prompt string) (approvalMsg, chan string) {
	reply := make(chan string, 1)
	return approvalMsg{task: id, prompt: prompt, reply: reply}, reply
}

// fakeRun marks a main turn in progress without running one; a run still
// in progress at the end is ended as the real one would be.
func (c *testChat) fakeRun() {
	r := &activeRun{cancel: func() {}, done: make(chan struct{})}
	c.m.run = r
	c.t.Cleanup(func() {
		if c.m.run == r {
			c.update(runDoneMsg{gen: c.m.gen, res: core.TurnResult{Status: "ok"}})
		}
	})
}

func TestApproval_ResearcherWaitsForIdle(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.fakeRun()
	msg, reply := researcherApproval(2, "[research#2] approve shell: git log? [y/N/always]")
	c.update(msg)
	assert.Eq(t, c.m.approval == nil, true)
	assert.Eq(t, len(c.m.approvalPending), 1)
	assert.Eq(t, len(reply), 0) // not denied
	c.update(runDoneMsg{gen: c.m.gen, res: core.TurnResult{Status: "ok"}})
	if c.m.approval == nil || c.m.approval.task != 2 {
		t.Fatal("researcher prompt not opened after the turn ended")
	}
	assert.Eq(t, len(c.m.approvalPending), 0)
	c.submit("y")
	assert.Eq(t, <-reply, "y")
}

func TestApproval_MainStillDeniedWithoutRun(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	reply := make(chan string, 1)
	c.update(approvalMsg{prompt: "approve shell: x? [y/N/always]", reply: reply})
	assert.Eq(t, c.m.approval == nil, true)
	assert.Eq(t, <-reply, "")
}

func TestApproval_MainBeforeResearcher(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	res, resReply := researcherApproval(2, "[research#2] approve shell: git log? [y/N/always]")
	c.update(res)
	if c.m.approval == nil || c.m.approval.task != 2 {
		t.Fatal("researcher prompt not opened while idle")
	}
	c.fakeRun() // a main turn starts (e.g. a delivered task result)
	other, _ := researcherApproval(3, "[research#3] approve shell: ls? [y/N/always]")
	c.update(other)
	mainReply := make(chan string, 1)
	c.update(approvalMsg{prompt: "approve shell: go test? [y/N/always]", reply: mainReply})
	assert.Eq(t, c.m.approval.task, 2) // still shown
	assert.Eq(t, len(c.m.approvalPending), 2)
	assert.Eq(t, c.m.approvalPending[0].task, 0) // main jumps the queue
	c.submit("y")
	assert.Eq(t, <-resReply, "y")
	if c.m.approval == nil || c.m.approval.task != 0 {
		t.Fatal("main prompt did not open next")
	}
	c.submit("y")
	assert.Eq(t, <-mainReply, "y")
	assert.Eq(t, c.m.approval == nil, true) // research#3 waits for the turn
	assert.Eq(t, len(c.m.approvalPending), 1)
}

func TestApproval_ResearcherOldestFirstAfterAsks(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.fakeRun()
	r2, _ := researcherApproval(2, "[research#2] approve shell: a? [y/N/always]")
	r3, _ := researcherApproval(3, "[research#3] approve shell: b? [y/N/always]")
	c.update(r2)
	c.update(r3)
	got := make(chan string, 1)
	c.update(askMsg{prompt: "trust?", reply: got})
	c.update(runDoneMsg{gen: c.m.gen, res: core.TurnResult{Status: "ok"}})
	if c.m.ask == nil || c.m.approval != nil {
		t.Fatal("pending question should open before researcher prompts")
	}
	c.submit("y")
	assert.Eq(t, <-got, "y")
	assert.Eq(t, c.m.approval == nil, true) // the answer's keys were just pressed
	c.idle()
	if c.m.approval == nil || c.m.approval.task != 2 {
		t.Fatal("oldest researcher prompt should open next")
	}
}

// steerChat is a chat whose task manager runs one researcher (#2) that
// blocks until stopped; it returns that researcher's session.
func steerChat(t *testing.T) (*testChat, *core.Session) {
	t.Helper()
	b := newTestBackend(t)
	c := newTestChat(t, b)
	dir := t.TempDir()
	log, err := core.OpenEventLog(filepath.Join(dir, "events.jsonl"), nil, nil)
	assert.NoErr(t, err)
	prov := &fake.Provider{Turns: []fake.Turn{{Block: true}}}
	sessions := make(chan *core.Session, 1)
	mgr := tasks.New(tasks.Config{
		Dir: filepath.Join(dir, "tasks"), Policy: core.ExecPolicy{Root: b.root}, Log: log, NextID: 2,
		Research: func(spec tasks.ResearchSpec) (tasks.Researcher, error) {
			rlog, err := core.OpenEventLog(spec.EventsPath, nil, nil)
			if err != nil {
				return tasks.Researcher{}, err
			}
			ex := &core.Executor{Reg: core.NewRegistry(tools.ReadOnly()...), Policy: core.ExecPolicy{Root: b.root}, Gate: core.AllowAll{}, Log: rlog}
			s, err := core.NewSession(core.SessionConfig{
				Provider: prov, Model: "m", System: "research", Exec: ex, Log: rlog,
				UI: core.NewQuietUI(), MaxTurns: 10, WrapUp: true,
			})
			if err != nil {
				_ = rlog.Close()
				return tasks.Researcher{}, err
			}
			sessions <- s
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
	tk, err := mgr.StartResearch("look around", "agent")
	assert.NoErr(t, err)
	assert.Eq(t, tk.ID, 2)
	return c, <-sessions
}

func TestApproval_ResearcherFreeTextSteersResearcher(t *testing.T) {
	c, rs := steerChat(t)
	msg, reply := researcherApproval(2, "[research#2] approve shell: git log? [y/N/always]")
	c.update(msg)
	c.submit("look at core/")
	assert.Eq(t, <-reply, "look at core/")
	eqStrings(t, rs.TakeSteering(), []string{"look at core/"})
	assert.Eq(t, len(c.m.queued), 0)
	assert.Eq(t, len(c.m.live.Session.TakeSteering()), 0)
	assert.Eq(t, c.m.approval == nil, true)
}

func TestApproval_ResearcherGoneWhileQueued(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.fakeRun()
	r2, reply2 := researcherApproval(2, "[research#2] approve shell: a? [y/N/always]")
	r3, _ := researcherApproval(3, "[research#3] approve shell: b? [y/N/always]")
	c.update(r2)
	c.update(r3)
	c.update(approvalGoneMsg{reply: reply2})
	assert.Eq(t, len(c.m.approvalPending), 1)
	assert.Eq(t, c.m.approvalPending[0].task, 3)
}

func TestApproval_ResearcherGoneWhileOpen(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	r2, reply2 := researcherApproval(2, "[research#2] approve shell: a? [y/N/always]")
	c.update(r2)
	c.typeText("half an answer")
	c.update(approvalGoneMsg{reply: reply2})
	assert.Eq(t, c.m.approval == nil, true)
	assert.Eq(t, c.m.input.Value(), "") // the unsent answer goes with the prompt
}

func TestQuit_DeniesParkedApprovals(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	r2, reply2 := researcherApproval(2, "[research#2] approve shell: a? [y/N/always]")
	r3, reply3 := researcherApproval(3, "[research#3] approve shell: b? [y/N/always]")
	c.update(r2) // opens: idle
	c.update(r3) // waits behind it
	c.update(ctrlC())
	c.update(ctrlC())
	assert.Eq(t, c.m.quitting, true)
	assert.Eq(t, answered(t, reply2), "")
	assert.Eq(t, answered(t, reply3), "")
	assert.Eq(t, c.m.approval == nil, true)
	assert.Eq(t, len(c.m.approvalPending), 0)
}

func TestApproval_EscOnResearcherOpensNextQueued(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	r2, reply2 := researcherApproval(2, "[research#2] approve shell: a? [y/N/always]")
	r3, _ := researcherApproval(3, "[research#3] approve shell: b? [y/N/always]")
	c.update(r2)
	c.update(r3)
	c.key("esc")
	assert.Eq(t, answered(t, reply2), "")
	c.idle() // Esc was a key press: the next prompt waits for a pause
	if c.m.approval == nil || c.m.approval.task != 3 {
		t.Fatal("queued researcher prompt did not open after Esc")
	}
	assert.Eq(t, len(c.m.approvalPending), 0)
}

func TestApproval_EscOnResearcherOpensPendingAsk(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	r2, reply2 := researcherApproval(2, "[research#2] approve shell: a? [y/N/always]")
	c.update(r2)
	got := make(chan string, 1)
	c.update(askMsg{prompt: "trust?", reply: got})
	assert.Eq(t, c.m.ask == nil, true) // waits behind the open prompt
	c.key("esc")
	assert.Eq(t, answered(t, reply2), "")
	if c.m.ask == nil {
		t.Fatal("pending question did not open after Esc")
	}
	c.submit("y")
	assert.Eq(t, <-got, "y")
}

// idle lets the owner's last key press age past researcherPromptIdle and
// delivers the armed re-check.
func (c *testChat) idle() {
	c.now = c.now.Add(researcherPromptIdle)
	c.update(parkedTickMsg{})
}

func TestApproval_ResearcherWaitsForDraft(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("half a thought")
	c.now = c.now.Add(time.Minute) // long idle, but a draft is in the box
	msg, reply := researcherApproval(2, "[research#2] approve shell: git log? [y/N/always]")
	c.update(msg)
	assert.Eq(t, c.m.approval == nil, true)
	assert.Eq(t, len(c.m.approvalPending), 1)
	assert.Eq(t, len(reply), 0)
	assert.Eq(t, len(c.ticks), 1) // re-checked later, not busy
	c.update(parkedTickMsg{})
	assert.Eq(t, c.m.approval == nil, true)
	assert.Eq(t, c.m.input.Value(), "half a thought")
	for range len("half a thought") {
		c.key("backspace")
	}
	c.idle()
	if c.m.approval == nil || c.m.approval.task != 2 {
		t.Fatal("researcher prompt not opened once the box was empty and idle")
	}
}

func TestApproval_ResearcherWaitsForTypingPause(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("x")
	c.key("backspace") // empty again, but a key was just pressed
	c.now = c.now.Add(researcherPromptIdle / 2)
	msg, _ := researcherApproval(2, "[research#2] approve shell: git log? [y/N/always]")
	c.update(msg)
	assert.Eq(t, c.m.approval == nil, true)
	assert.Eq(t, len(c.ticks), 1)
	assert.Eq(t, c.ticks[0], researcherPromptIdle/2) // armed for when the pause is long enough
	other, _ := researcherApproval(3, "[research#3] approve shell: ls? [y/N/always]")
	c.update(other)
	assert.Eq(t, len(c.ticks), 1) // one pending tick at a time
	c.now = c.now.Add(researcherPromptIdle / 2)
	c.update(parkedTickMsg{})
	if c.m.approval == nil || c.m.approval.task != 2 {
		t.Fatal("researcher prompt not opened after the pause")
	}
}

func TestApproval_ResearcherOpensWhenIdleAndEmpty(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	msg, _ := researcherApproval(2, "[research#2] approve shell: git log? [y/N/always]")
	c.update(msg)
	if c.m.approval == nil || c.m.approval.task != 2 {
		t.Fatal("researcher prompt not opened on an idle chat")
	}
	assert.Eq(t, len(c.ticks), 0)
}

func TestApproval_MainOpensOverTyping(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.fakeRun()
	c.typeText("half a thought")
	reply := make(chan string, 1)
	c.update(approvalMsg{prompt: "approve shell: go test? [y/N/always]", reply: reply})
	if c.m.approval == nil || c.m.approval.task != 0 {
		t.Fatal("main prompt should open at once")
	}
}

func TestApproval_ResearcherNotOpenedWhileQuitting(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.m.quitting = true
	msg, _ := researcherApproval(2, "[research#2] approve shell: git log? [y/N/always]")
	c.update(msg)
	assert.Eq(t, c.m.approval == nil, true)
	c.m.quitting = false // let cleanup close the session as usual
}

func TestApproval_ResearcherPromptAllowsTasksStop(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	dir := t.TempDir()
	log, err := core.OpenEventLog(filepath.Join(dir, "events.jsonl"), nil, nil)
	assert.NoErr(t, err)
	gate := NewGate(core.ShellOnly, false, nil, c.m.send)
	prov := &fake.Provider{Turns: []fake.Turn{{Calls: []fake.Call{{Name: "shell", Args: string(shellArgs("git log"))}}}}}
	mgr := tasks.New(tasks.Config{
		Dir: filepath.Join(dir, "tasks"), Policy: core.ExecPolicy{Root: b.root}, Log: log, NextID: 2,
		Research: func(spec tasks.ResearchSpec) (tasks.Researcher, error) {
			rlog, err := core.OpenEventLog(spec.EventsPath, nil, nil)
			if err != nil {
				return tasks.Researcher{}, err
			}
			ex := &core.Executor{
				Reg: core.NewRegistry(tools.Shell{}), Policy: core.ExecPolicy{Root: b.root},
				Gate: gate.ForTask(spec.ID, spec.Waiting), Log: rlog,
			}
			s, err := core.NewSession(core.SessionConfig{
				Provider: prov, Model: "m", System: "research", Exec: ex, Log: rlog,
				UI: core.NewQuietUI(), MaxTurns: 10,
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
	_, err = mgr.StartResearch("look around", "agent")
	assert.NoErr(t, err)
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(approvalMsg); return ok })
	if c.m.approval == nil || c.m.approval.task != 2 {
		t.Fatal("researcher prompt not opened")
	}
	c.submit("/help")
	if c.m.approval == nil {
		t.Fatal("another command closed the prompt")
	}
	c.submit("/tasks stop 2")
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(approvalGoneMsg); return ok })
	assert.Eq(t, c.m.approval == nil, true)
	assert.Contains(t, c.printedText(), "stopping task #2")
	c.waitTask(2, "stopped")
}

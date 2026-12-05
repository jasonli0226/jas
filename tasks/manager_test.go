//go:build unix

package tasks

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers/fake"
)

type event struct {
	typ  string
	data any
}

// memLog is an in-memory core.EventLog that records (type, data).
type memLog struct {
	mu     sync.Mutex
	events []event
}

func (l *memLog) Append(typ string, data any) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, event{typ, data})
	return nil
}
func (l *memLog) AppendID(typ string, data any) (string, error) { return "", l.Append(typ, data) }
func (l *memLog) AppendSync(typ string, data any) error         { return l.Append(typ, data) }
func (l *memLog) Sync() error                                   { return nil }
func (l *memLog) Close() error                                  { return nil }

func (l *memLog) all() []event {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]event(nil), l.events...)
}

func (l *memLog) of(typ string) []any {
	var out []any
	for _, e := range l.all() {
		if e.typ == typ {
			out = append(out, e.data)
		}
	}
	return out
}

func newManager(t *testing.T, mutate ...func(*Config)) (*Manager, *memLog) {
	t.Helper()
	log := &memLog{}
	c := Config{
		Dir:    filepath.Join(t.TempDir(), "tasks"),
		Policy: core.ExecPolicy{Root: t.TempDir()},
		Log:    log,
		NextID: 1,
	}
	for _, f := range mutate {
		f(&c)
	}
	m := New(c)
	t.Cleanup(m.StopAll)
	return m, log
}

func waitIdle(t *testing.T, m *Manager, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	for m.Running() > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d tasks still running after %s", m.Running(), within)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func finished(t *testing.T, log *memLog, i int) core.TaskFinished {
	t.Helper()
	evs := log.of(core.EvTaskFinished)
	if len(evs) <= i {
		t.Fatalf("got %d task_finished events, want > %d", len(evs), i)
	}
	return evs[i].(core.TaskFinished)
}

// Every delivered result carries the untrusted-data note under its header.
func TestManager_DeliveredResultNotesUntrusted(t *testing.T) {
	m, log := newManager(t)
	_, err := m.StartShell("echo hi", 0, "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	fin := finished(t, log, 0)
	assert.Contains(t, fin.Result, UntrustedNote)
	assert.Contains(t, fin.Result, "[background task #1 finished:")
}

func TestManager_ShellDone(t *testing.T) {
	m, log := newManager(t)
	task, err := m.StartShell("echo hi", 0, "agent")
	assert.NoErr(t, err)
	assert.Eq(t, task.ID, 1)
	assert.Eq(t, task.State, StateRunning)
	waitIdle(t, m, 5*time.Second)

	evs := log.all()
	assert.Eq(t, evs[0].typ, core.EvTaskStarted)
	assert.Eq(t, evs[0].data.(core.TaskStarted), core.TaskStarted{ID: 1, Kind: "shell", Label: "echo hi", By: "agent", Log: task.LogPath})
	assert.Eq(t, evs[1].typ, core.EvTaskFinished)
	fin := finished(t, log, 0)
	assert.Eq(t, fin.State, "done")
	assert.Eq(t, *fin.ExitCode, 0)
	got, ok := m.Get(1)
	assert.Eq(t, ok, true)
	assert.Eq(t, got.State, StateDone)
	assert.Eq(t, *got.ExitCode, 0)
	assert.Eq(t, got.Ended.IsZero(), false)

	text, ids := m.Deliver("message")
	assert.Contains(t, text, "hi")
	assert.Contains(t, text, "shell `echo hi`")
	assert.Eq(t, text, fin.Result)
	assert.Eq(t, len(ids), 1)
	assert.Eq(t, ids[0], 1)
	dl := log.of(core.EvTaskDelivered)
	assert.Eq(t, len(dl), 1)
	assert.Eq(t, dl[0].(core.TaskDelivered), core.TaskDelivered{ID: 1, Via: "message"})

	text, ids = m.Deliver("message")
	assert.Eq(t, text, "")
	assert.Eq(t, len(ids), 0)
}

func TestManager_PipefailHint(t *testing.T) {
	m, log := newManager(t)
	_, err := m.StartShell("echo hi | grep hi", 0, "agent") // quoted-pipe false positive is accepted; see pipefailHintFor
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	fin := finished(t, log, 0)
	assert.Contains(t, fin.Result, "set -o pipefail")
	text, _ := m.Deliver("message")
	assert.Contains(t, text, "set -o pipefail")
}

func TestManager_NoPipefailHintWithoutPipe(t *testing.T) {
	m, log := newManager(t)
	_, err := m.StartShell("echo hi", 0, "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	fin := finished(t, log, 0)
	assert.NotContains(t, fin.Result, "set -o pipefail")
}

func TestManager_NoPipefailHintOnFailure(t *testing.T) {
	m, log := newManager(t)
	_, err := m.StartShell("echo hi | grep nope", 0, "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	fin := finished(t, log, 0)
	assert.Eq(t, fin.State, "failed")
	assert.NotContains(t, fin.Result, "set -o pipefail")
}

func TestManager_NoPipefailHintForResearch(t *testing.T) {
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Text: "findings | with pipe"}}}}
	m, log := researchManager(t, f)
	_, err := m.StartResearch("a | b", "owner")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	for _, e := range log.all() { // a researcher's label may contain a pipe
		if e.typ == core.EvTaskFinished {
			assert.NotContains(t, e.data.(core.TaskFinished).Result, "set -o pipefail")
		}
	}
}

func TestManager_ExitCode(t *testing.T) {
	m, log := newManager(t)
	_, err := m.StartShell("exit 3", 0, "owner")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	fin := finished(t, log, 0)
	assert.Eq(t, fin.State, "failed")
	assert.Eq(t, *fin.ExitCode, 3)
	assert.Contains(t, fin.Result, "failed · exit 3")
}

// Every task_finished carries the same shape: exit_code (null when there
// is none), outcome, and a stop_reason for the no-exit states (#314).
func TestManager_FinishShape(t *testing.T) {
	m, log := newManager(t)
	task, err := m.StartShell("echo hi", 0, "owner") // done
	assert.NoErr(t, err)
	_, err = m.StartShell("exit 3", 0, "owner") // failed
	assert.NoErr(t, err)
	_, err = m.StartShell("sleep 5", 50*time.Millisecond, "owner") // timed_out
	assert.NoErr(t, err)
	stopTask, err := m.StartShell("sleep 300", 0, "owner") // stopped
	assert.NoErr(t, err)
	assert.NoErr(t, m.Stop(stopTask.ID))
	waitIdle(t, m, 5*time.Second)

	// Finishes race, so pick each event by task id, not by position.
	byID := map[int]core.TaskFinished{}
	for _, e := range log.of(core.EvTaskFinished) {
		f := e.(core.TaskFinished)
		byID[f.ID] = f
	}
	done := byID[task.ID]
	assert.Eq(t, done.Outcome, core.OutcomeDone)
	assert.Eq(t, done.StopReason, "")
	failed := byID[task.ID+1]
	assert.Eq(t, failed.Outcome, core.OutcomeFailed)
	assert.Eq(t, failed.ExitCode == nil, false)
	timed := byID[task.ID+2]
	assert.Eq(t, timed.State, "timed_out")
	assert.Eq(t, timed.ExitCode == nil, true)
	assert.Eq(t, timed.StopReason, StopTimeout)
	assert.Eq(t, timed.Outcome, core.OutcomeFailed)
	stopped := byID[stopTask.ID]
	assert.Eq(t, stopped.State, "stopped")
	assert.Eq(t, stopped.ExitCode == nil, true)
	assert.Eq(t, stopped.StopReason, StopStopped)
	assert.Eq(t, stopped.Outcome, core.OutcomeUnconfirmed)

	// The wire shape: exit_code present (null), not omitted.
	b, err := json.Marshal(stopped)
	assert.NoErr(t, err)
	assert.Contains(t, string(b), `"exit_code":null`)
	assert.Contains(t, string(b), `"outcome":"unconfirmed"`)
}

// A stopped task's snapshot and its result text say why there is no exit.
// A researcher's task_finished carries the same shape as a shell's (#314).
func TestManager_ResearchFinishShape(t *testing.T) {
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Text: "findings"}}}}
	m, log := researchManager(t, f)
	task, err := m.StartResearch("look", "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	byID := map[int]core.TaskFinished{}
	for _, e := range log.of(core.EvTaskFinished) {
		fin := e.(core.TaskFinished)
		byID[fin.ID] = fin
	}
	fin := byID[task.ID]
	assert.Eq(t, fin.State, "done")
	assert.Eq(t, fin.Outcome, core.OutcomeDone)
	assert.Eq(t, fin.StopReason, "")
	assert.Eq(t, fin.ExitCode == nil, true) // a researcher has no shell exit
	b, err := json.Marshal(fin)
	assert.NoErr(t, err)
	assert.Contains(t, string(b), `"outcome":"done"`)
}

// A stopped researcher's event says why, like a stopped shell's.
func TestManager_ResearchStoppedShape(t *testing.T) {
	f := &factory{prov: &fake.Provider{Turns: []fake.Turn{{Text: "waiting"}}}}
	m, log := researchManager(t, f)
	task, err := m.StartResearch("look", "agent")
	assert.NoErr(t, err)
	assert.NoErr(t, m.Stop(task.ID))
	waitIdle(t, m, 5*time.Second)
	for _, e := range log.of(core.EvTaskFinished) {
		fin := e.(core.TaskFinished)
		if fin.ID != task.ID {
			continue
		}
		assert.Eq(t, fin.State, "stopped")
		assert.Eq(t, fin.Outcome, core.OutcomeUnconfirmed)
		assert.Eq(t, fin.StopReason, StopStopped)
	}
}

func TestManager_StoppedResultSaysWhy(t *testing.T) {
	m, _ := newManager(t)
	task, err := m.StartShell("sleep 300", 0, "owner")
	assert.NoErr(t, err)
	assert.NoErr(t, m.Stop(task.ID))
	waitIdle(t, m, 5*time.Second)
	got, ok := m.Get(task.ID)
	assert.Eq(t, ok, true)
	assert.Eq(t, got.StopReason, StopStopped)
	assert.Eq(t, got.Outcome, core.OutcomeUnconfirmed)
	text, _ := m.Deliver("message")
	assert.Contains(t, text, "stopped")
}

func TestManager_Timeout(t *testing.T) {
	m, log := newManager(t)
	_, err := m.StartShell("sleep 5", 100*time.Millisecond, "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 3*time.Second)
	fin := finished(t, log, 0)
	assert.Eq(t, fin.State, "timed_out")
	assert.Eq(t, fin.ExitCode == nil, true)
}

func TestManager_StopKillsTree(t *testing.T) {
	m, log := newManager(t)
	task, err := m.StartShell("echo $$ > pid; sleep 300 & sleep 300", 0, "agent")
	assert.NoErr(t, err)
	pid := readPid(t, filepath.Join(m.policy.Root, "pid"))
	assert.NoErr(t, m.Stop(task.ID))
	waitIdle(t, m, 5*time.Second)
	assert.Eq(t, finished(t, log, 0).State, "stopped")
	deadline := time.Now().Add(5 * time.Second)
	for !errors.Is(syscall.Kill(-pid, 0), syscall.ESRCH) {
		if time.Now().After(deadline) {
			t.Fatalf("process group %d survived Stop", pid)
		}
		time.Sleep(20 * time.Millisecond)
	}
	assert.Eq(t, errors.Is(m.Stop(99), ErrUnknown), true)
}

func readPid(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil {
				return n
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pid file %s never appeared", path)
	return 0
}

func TestManager_StopAllWaitsForFinishEvents(t *testing.T) {
	m, log := newManager(t)
	for range 2 {
		_, err := m.StartShell("sleep 300", 0, "agent")
		assert.NoErr(t, err)
	}
	m.StopAll()
	assert.Eq(t, len(log.of(core.EvTaskFinished)), 2)
	assert.Eq(t, m.Running(), 0)
	for _, task := range m.List() {
		assert.Eq(t, task.State, StateStopped)
	}
}

func TestManager_Limit(t *testing.T) {
	m, _ := newManager(t)
	for range MaxRunning {
		_, err := m.StartShell("sleep 300", 0, "agent")
		assert.NoErr(t, err)
	}
	_, err := m.StartShell("sleep 300", 0, "agent")
	assert.Eq(t, errors.Is(err, ErrLimit), true)
	assert.Eq(t, err.Error(), "4 background tasks are already running; stop one first (/tasks)")
	assert.Eq(t, len(m.List()), MaxRunning)
	m.StopAll()
}

func TestManager_DeliverConcurrent(t *testing.T) {
	m, log := newManager(t)
	_, err := m.StartShell("echo once", 0, "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if text, _ := m.Deliver("inject"); text != "" {
				mu.Lock()
				got++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	assert.Eq(t, got, 1)
	assert.Eq(t, len(log.of(core.EvTaskDelivered)), 1)
}

func TestManager_DeliverIDs_OnlyNamed(t *testing.T) {
	m, _ := newManager(t, func(c *Config) {
		c.Pending = []core.PendingTask{{ID: 1, Text: "r1"}, {ID: 2, Text: "r2"}}
	})
	text, ids := m.DeliverIDs([]int{1}, "message")
	assert.Eq(t, text, "r1")
	if !slices.Equal(ids, []int{1}) {
		t.Fatalf("ids %v, want [1]", ids)
	}
	if !slices.Equal(m.Held(), []core.PendingTask{{ID: 2, Text: "r2"}}) {
		t.Fatalf("held %v, want task 2", m.Held())
	}

	// A second take of 1 finds nothing: it is out; 2 is still held.
	text, ids = m.DeliverIDs([]int{1}, "message")
	assert.Eq(t, text, "")
	assert.Eq(t, len(ids), 0)
	text, ids = m.Deliver("message")
	assert.Eq(t, text, "r2")
	if !slices.Equal(ids, []int{2}) {
		t.Fatalf("ids %v, want [2]", ids)
	}
}

func TestManager_DeliverIDs_UnknownIgnored(t *testing.T) {
	m, log := newManager(t, func(c *Config) { c.Pending = []core.PendingTask{{ID: 1, Text: "r1"}} })
	text, ids := m.DeliverIDs([]int{99}, "message")
	assert.Eq(t, text, "")
	assert.Eq(t, len(ids), 0)
	assert.Eq(t, len(log.of(core.EvTaskDelivered)), 0)
	assert.Eq(t, len(m.Held()), 1)
}

func TestManager_DeliverIDs_Concurrent(t *testing.T) {
	m, log := newManager(t, func(c *Config) { c.Pending = []core.PendingTask{{ID: 1, Text: "once"}} })
	var wg sync.WaitGroup
	var mu sync.Mutex
	got := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if text, _ := m.DeliverIDs([]int{1}, "inject"); text != "" {
				mu.Lock()
				got++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	assert.Eq(t, got, 1)
	assert.Eq(t, len(log.of(core.EvTaskDelivered)), 1)
}

func TestManager_HeldSnapshot(t *testing.T) {
	m, _ := newManager(t, func(c *Config) { c.Pending = []core.PendingTask{{ID: 1, Text: "r1"}} })
	held := m.Held()
	if !slices.Equal(held, []core.PendingTask{{ID: 1, Text: "r1"}}) {
		t.Fatalf("held %v, want task 1", held)
	}
	_, _ = m.Deliver("message")
	// A copy, not the live slice: the snapshot is unchanged.
	if !slices.Equal(held, []core.PendingTask{{ID: 1, Text: "r1"}}) {
		t.Fatal("Held returned the live slice")
	}
	assert.Eq(t, len(m.Held()), 0)
}

func TestManager_ResumeSeeds(t *testing.T) {
	m, _ := newManager(t, func(c *Config) {
		c.NextID = 3
		c.Pending = []core.PendingTask{{ID: 2, Text: "r2"}}
	})
	text, ids := m.Deliver("message")
	assert.Eq(t, text, "r2")
	assert.Eq(t, len(ids), 1)
	assert.Eq(t, ids[0], 2)
	task, err := m.StartShell("true", 0, "agent")
	assert.NoErr(t, err)
	assert.Eq(t, task.ID, 3)
}

// A resumed session knows its pre-resume tasks: /tasks lists them and
// /tasks <n> reads their logs, which live on from before the resume.
func TestManager_KnownTasks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "tasks")
	assert.NoErr(t, os.MkdirAll(dir, 0o700))
	log1 := filepath.Join(dir, "1.log")
	assert.NoErr(t, os.WriteFile(log1, []byte("hello\n"), 0o600))
	zero := time.Time{}
	one := 1
	m, _ := newManager(t, func(c *Config) {
		c.Dir = dir
		c.NextID = 3
		c.Known = []core.TaskEvent{
			{
				Type: core.EvTaskStarted, ID: 1, Kind: "shell", Label: "npm test", By: "agent",
				Log: log1,
			},
			{
				Type: core.EvTaskFinished, ID: 1, Kind: "shell", State: string(StateDone),
				ExitCode: &one, Duration: 30000,
			},
		}
	})
	list := m.List()
	if len(list) != 1 {
		t.Fatalf("List = %+v", list)
	}
	got := list[0]
	assert.Eq(t, got.ID, 1)
	assert.Eq(t, got.Kind, "shell")
	assert.Eq(t, got.Label, "npm test")
	assert.Eq(t, got.State, StateDone)
	assert.Eq(t, got.LogPath, log1)
	if got.ExitCode == nil || *got.ExitCode != 1 {
		t.Fatalf("ExitCode = %v", got.ExitCode)
	}
	assert.Eq(t, got.Started, zero)
	assert.Eq(t, got.Ended, zero) // a replayed finish carries no wall-clock time

	t1, ok := m.Get(1)
	assert.Eq(t, ok, true)
	assert.Eq(t, t1.LogPath, log1)
	_, ok = m.Get(2)
	assert.Eq(t, ok, false)

	out, err := m.Output(1, -1, 100)
	assert.NoErr(t, err)
	assert.Contains(t, out, "hello")

	// Finished known tasks are not running, and Stop refuses them.
	assert.Eq(t, m.Running(), 0)
	assert.Eq(t, m.Stop(1) != nil, true)
	m.StopAll() // must not block on known tasks

	// New work ids continue after them.
	task, err := m.StartShell("true", 0, "agent")
	assert.NoErr(t, err)
	assert.Eq(t, task.ID, 3)
}

func TestManager_ResultTailCapped(t *testing.T) {
	m, log := newManager(t, func(c *Config) { c.Policy.MaxOutput = 1000 })
	_, err := m.StartShell("yes | head -c 200000; echo LAST-LINE", 0, "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 10*time.Second)
	res := finished(t, log, 0).Result
	assert.Contains(t, res, "[… earlier output in task_output 1]")
	_, fenced, ok := strings.Cut(res, "```\n")
	assert.Eq(t, ok, true)
	fenced, ok = strings.CutSuffix(fenced, "\n```")
	assert.Eq(t, ok, true)
	if len(fenced) > 1000 {
		t.Fatalf("fenced output is %d bytes, want <= 1000", len(fenced))
	}
	assert.Eq(t, strings.HasSuffix(fenced, "y\nLAST-LINE"), true)
	assert.Eq(t, strings.HasPrefix(fenced, "y\n"), true) // cut at a line start
}

func TestManager_ResultRedacted(t *testing.T) {
	const secret = "sk-or-v1-abcdefghijklmnopqrstuvwxyz0123"
	m, log := newManager(t, func(c *Config) {
		c.Redact = (&core.Redactor{Exact: []string{"hunter2-label"}}).Redact
	})
	_, err := m.StartShell("echo key="+secret+" # hunter2-label", 0, "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	text, _ := m.Deliver("message")
	assert.NotContains(t, text, secret)
	assert.NotContains(t, text, "hunter2-label") // the label is redacted too
	assert.Contains(t, text, "[REDACTED:openai_key]")
	assert.Contains(t, text, "[REDACTED:exact]")
	assert.Eq(t, text, finished(t, log, 0).Result)
}

func TestManager_ResultKeepsWhitespace(t *testing.T) {
	m, log := newManager(t)
	_, err := m.StartShell(`printf 'a\n    indented\n\tTabbed  two-spaces\r\n\033[31mred\n'`, 0, "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	res := finished(t, log, 0).Result
	assert.Contains(t, res, "a\n    indented\n\tTabbed  two-spaces\n")
	assert.Contains(t, res, `\x1b[31mred`) // control runes are still escaped
	assert.NotContains(t, res, "\x1b")
}

// probeLog records Running() at the moment task_finished is appended.
type probeLog struct {
	memLog
	m       *Manager
	running []int
}

func (l *probeLog) Append(typ string, data any) error {
	if typ == core.EvTaskFinished {
		l.running = append(l.running, l.m.Running())
	}
	return l.memLog.Append(typ, data)
}

func TestManager_StateSetBeforeFinishedEvent(t *testing.T) {
	log := &probeLog{}
	m := New(Config{
		Dir:    filepath.Join(t.TempDir(), "tasks"),
		Policy: core.ExecPolicy{Root: t.TempDir()},
		Log:    log,
		NextID: 1,
	})
	log.m = m
	t.Cleanup(m.StopAll)
	_, err := m.StartShell("true", 0, "agent")
	assert.NoErr(t, err)
	deadline := time.Now().Add(5 * time.Second)
	for len(log.of(core.EvTaskFinished)) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no task_finished event")
		}
		time.Sleep(10 * time.Millisecond)
	}
	assert.Eq(t, len(log.running), 1)
	assert.Eq(t, log.running[0], 0)
}

func TestManager_Output(t *testing.T) {
	m, _ := newManager(t)
	_, err := m.StartShell("printf abcdefghij", 0, "agent")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)
	out, err := m.Output(1, -1, 3)
	assert.NoErr(t, err)
	assert.Eq(t, out, "hij")
	out, err = m.Output(1, 2, 3)
	assert.NoErr(t, err)
	assert.Eq(t, out, "cde")
	_, err = m.Output(7, 0, 3)
	assert.Eq(t, errors.Is(err, ErrUnknown), true)
}

func TestManager_LabelRedacted(t *testing.T) {
	root := t.TempDir()
	m, log := newManager(t, func(c *Config) {
		c.Policy.Root = root
		c.Redact = (&core.Redactor{Exact: []string{"hunter2-label"}}).Redact
	})
	task, err := m.StartShell("printf hunter2-label > out.txt", 0, "owner")
	assert.NoErr(t, err)
	waitIdle(t, m, 5*time.Second)

	want := "printf [REDACTED:exact] > out.txt"
	assert.Eq(t, task.Label, want)
	assert.Eq(t, log.all()[0].data.(core.TaskStarted).Label, want)
	got, _ := m.Get(1)
	assert.Eq(t, got.Label, want)
	assert.Eq(t, m.List()[0].Label, want)
	// The command itself runs unredacted.
	out, err := os.ReadFile(filepath.Join(root, "out.txt"))
	assert.NoErr(t, err)
	assert.Eq(t, string(out), "hunter2-label")
}

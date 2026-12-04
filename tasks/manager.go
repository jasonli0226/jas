// Package tasks runs a chat session's background jobs: shell commands that
// keep running while the conversation goes on. A Manager starts them, keeps
// each job's output in a bounded log file, logs task_started, task_finished
// and task_delivered events, and holds finished results until Deliver hands
// each to the agent exactly once.
package tasks

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/tools"
)

const (
	// MaxRunning is how many background tasks may run at once.
	MaxRunning = 4
	// DefaultShellTimeout is the timeout callers use for a shell task that
	// names none.
	DefaultShellTimeout = 30 * time.Minute
	// MaxLogBytes bounds each task's log file.
	MaxLogBytes = 10 << 20
)

// ErrLimit refuses a task while MaxRunning tasks run.
var ErrLimit = fmt.Errorf("%d background tasks are already running; stop one first (/tasks)", MaxRunning)

// ErrUnknown is the error for a task id the manager does not know.
var ErrUnknown = errors.New("no such task")

// State is where a task is in its life.
type State string

const (
	StateRunning  State = "running"
	StateWaiting  State = "waiting" // a researcher's approval is parked
	StateDone     State = "done"
	StateFailed   State = "failed"
	StateStopped  State = "stopped"
	StateTimedOut State = "timed_out"
)

const kindShell = "shell"

// Task is a snapshot of one background task.
type Task struct {
	ID       int
	Kind     string // "shell" | "research"
	Label    string // the command or the prompt's first line, redacted
	By       string // "agent" | "owner"
	State    State
	Started  time.Time
	Ended    time.Time // zero while running
	ExitCode *int
	LogPath  string
}

// Config wires a Manager to its session.
type Config struct {
	Dir     string          // <session dir>/tasks
	Policy  core.ExecPolicy // Root, Env, MaxOutput
	Log     core.EventLog   // the session's (UI-forwarding) log
	Now     func() time.Time
	NextID  int                // 1 + ReplayState.MaxTaskID
	Pending []core.PendingTask // ReplayState.PendingTasks
	// Known lists a resumed session's replayed task events, so /tasks and
	// /tasks <n> know its pre-resume tasks (state + log path). Their log
	// files live on from before the resume; their times are unknown.
	Known []core.TaskEvent
	// Redact scrubs secrets from a result's output and label before it is
	// held, logged or delivered (the session's Redactor.Redact); nil keeps
	// the text as is.
	Redact func(string) string
	// Research builds a researcher's session; nil: researchers unavailable.
	Research func(ResearchSpec) (Researcher, error)
}

// job is a task plus what stops and awaits it.
type job struct {
	Task
	command string        // the command as run, or the research prompt; Label is its redacted form
	sess    *core.Session // a researcher's session; nil for shell
	cancel  context.CancelFunc
	done    chan struct{} // closed once the finish event is logged
}

// Manager owns one chat session's background tasks. One mutex guards jobs
// and held; it is never held across an event-log append or RunShell, since
// the log may block until the chat's event loop reads, and the event loop
// calls Stop.
type Manager struct {
	dir      string
	policy   core.ExecPolicy
	log      core.EventLog
	now      func() time.Time
	redact   func(string) string
	research func(ResearchSpec) (Researcher, error)

	mu     sync.Mutex
	nextID int
	jobs   map[int]*job
	held   []core.PendingTask
}

// New returns a Manager; c.Pending start out held for Deliver and c.Known
// becomes the read-only tasks of a resumed session.
func New(c Config) *Manager {
	m := &Manager{
		dir:      c.Dir,
		policy:   c.Policy,
		log:      c.Log,
		now:      c.Now,
		redact:   c.Redact,
		research: c.Research,
		nextID:   max(c.NextID, 1),
		jobs:     map[int]*job{},
		held:     append([]core.PendingTask(nil), c.Pending...),
	}
	m.replayKnown(c.Known)
	if m.now == nil {
		m.now = time.Now
	}
	if m.redact == nil {
		m.redact = func(s string) string { return s }
	}
	return m
}

// replayKnown turns a resumed session's task events into finished jobs with
// no goroutine behind them: each task's last task_started fixes its label
// and log path, its last task_finished its state, and a task that was still
// running when the chat ended is stopped (the close killed it then).
func (m *Manager) replayKnown(evs []core.TaskEvent) {
	for _, ev := range evs {
		j := m.jobs[ev.ID]
		if j == nil {
			if ev.Type != core.EvTaskStarted {
				continue // a finish without a start: nothing to show
			}
			j = &job{}
			m.jobs[ev.ID] = j
		}
		switch ev.Type {
		case core.EvTaskStarted:
			j.Task = Task{
				ID: ev.ID, Kind: kindOf(ev), Label: ev.Label, By: ev.By,
				State: StateRunning, LogPath: ev.Log,
			}
		case core.EvTaskFinished:
			j.State, j.ExitCode = State(ev.State), ev.ExitCode
		}
	}
	for id, j := range m.jobs {
		if j.State == StateRunning {
			j.State = StateStopped // the chat's close killed it
		}
		if j.ID == 0 {
			j.ID = id
		}
	}
}

// kindOf is a task event's kind; old logs carry none, and those were shell.
func kindOf(ev core.TaskEvent) string {
	if ev.Kind != "" {
		return ev.Kind
	}
	return kindShell
}

// StartShell starts command in the platform shell in the policy root and
// returns at once. timeout 0 means none. It refuses with ErrLimit while
// MaxRunning tasks run.
func (m *Manager) StartShell(command string, timeout time.Duration, by string) (Task, error) {
	j, ctx, err := m.reserve(kindShell, command, m.redact(command), by, timeout)
	if err != nil {
		return Task{}, err
	}
	lf, err := m.openLog(j)
	if err == nil {
		err = m.log.Append(core.EvTaskStarted, core.TaskStarted{
			ID: j.ID, Kind: j.Kind, Label: j.Label, By: j.By, Log: j.LogPath,
		})
		if err != nil {
			lf.Close()
		}
	}
	if err != nil {
		m.unreserve(j)
		return Task{}, err
	}
	go m.run(ctx, j, lf)
	return m.snapshot(j), nil
}

// reserve takes the next id and a running slot, under the mutex so the
// limit holds against concurrent starts.
func (m *Manager) reserve(kind, command, label, by string, timeout time.Duration) (*job, context.Context, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.running() >= MaxRunning {
		return nil, nil, ErrLimit
	}
	id := m.nextID
	m.nextID++
	ext := ".log"
	if kind == kindResearch {
		ext = ".md"
	}
	ctx, cancel := context.WithCancel(context.Background())
	if timeout > 0 {
		var cancelTimeout context.CancelFunc
		ctx, cancelTimeout = context.WithTimeout(ctx, timeout)
		parent := cancel
		cancel = func() { cancelTimeout(); parent() }
	}
	j := &job{
		Task: Task{
			ID: id, Kind: kind, Label: label, By: by, State: StateRunning,
			Started: m.now(), LogPath: filepath.Join(m.dir, strconv.Itoa(id)+ext),
		},
		command: command,
		cancel:  cancel,
		done:    make(chan struct{}),
	}
	m.jobs[id] = j
	return j, ctx, nil
}

// unreserve forgets a job that never started.
func (m *Manager) unreserve(j *job) {
	j.cancel()
	m.mu.Lock()
	delete(m.jobs, j.ID)
	m.mu.Unlock()
	close(j.done)
}

func (m *Manager) openLog(j *job) (*logFile, error) {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return nil, fmt.Errorf("task log: %w", err)
	}
	lf, err := openLogFile(j.LogPath, MaxLogBytes)
	if err != nil {
		return nil, fmt.Errorf("task log: %w", err)
	}
	return lf, nil
}

// run runs the job to its end, logs task_finished with the result text, and
// holds the result for Deliver.
func (m *Manager) run(ctx context.Context, j *job, lf *logFile) {
	defer close(j.done)
	code, runErr := tools.RunShell(ctx, m.policy.Root, j.command, tools.ShellEnv(m.policy.Env), lf)
	lf.Close()
	j.cancel()

	t := m.snapshot(j)
	t.State, t.ExitCode = finishState(code, runErr)
	t.Ended = m.now()
	text := resultText(t, m.policy.OutputLimit(), m.redact)
	// The state changes before task_finished is logged, so a UI rendering
	// that event already sees the task as ended (Running, Get).
	m.mu.Lock()
	j.State, j.ExitCode, j.Ended = t.State, t.ExitCode, t.Ended
	m.mu.Unlock()
	// Best effort, like the other background appends: there is no caller to
	// report to, and the result is still held and delivered.
	_ = m.log.Append(core.EvTaskFinished, core.TaskFinished{
		ID: t.ID, Kind: t.Kind, State: string(t.State), ExitCode: t.ExitCode,
		DurationMS: t.Ended.Sub(t.Started).Milliseconds(), Result: text,
	})

	// Held only after the append, so task_delivered never precedes
	// task_finished in the log.
	m.mu.Lock()
	m.held = append(m.held, core.PendingTask{ID: t.ID, Text: text})
	m.mu.Unlock()
}

// finishState maps RunShell's outcome to a task state and exit code.
func finishState(code int, err error) (State, *int) {
	var exitErr *exec.ExitError
	switch {
	case err == nil:
		return StateDone, &code
	case errors.Is(err, context.DeadlineExceeded):
		return StateTimedOut, nil
	case errors.Is(err, context.Canceled):
		return StateStopped, nil
	case errors.As(err, &exitErr):
		return StateFailed, &code
	default:
		return StateFailed, nil
	}
}

func (m *Manager) snapshot(j *job) Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	return j.Task
}

// List returns every task, by id.
func (m *Manager) List() []Task {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Task, 0, len(m.jobs))
	for _, j := range m.jobs {
		out = append(out, j.Task)
	}
	sort.Slice(out, func(a, b int) bool { return out[a].ID < out[b].ID })
	return out
}

// Get returns the task with id.
func (m *Manager) Get(id int) (Task, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Task{}, false
	}
	return j.Task, true
}

// live reports whether the job has not ended (running, or a researcher
// waiting on an approval).
func (j *job) live() bool { return j.State == StateRunning || j.State == StateWaiting }

// Output reads up to limit bytes of task id's log from offset; offset < 0
// reads the last limit bytes. limit <= 0 means the policy's output limit.
func (m *Manager) Output(id int, offset, limit int) (string, error) {
	t, ok := m.Get(id)
	if !ok {
		return "", ErrUnknown
	}
	if limit <= 0 {
		limit = m.policy.OutputLimit()
	}
	f, err := os.Open(t.LogPath)
	if errors.Is(err, os.ErrNotExist) && t.Kind == kindResearch {
		// A live researcher writes its report only at the end; a finished
		// pre-resume task whose report file is gone says so instead.
		if t.State == StateRunning || t.State == StateWaiting {
			return fmt.Sprintf("task #%d is still researching", id), nil
		}
		return fmt.Sprintf("task #%d finished but its report file is gone", id), nil
	}
	if err != nil {
		return "", err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", err
	}
	start := int64(offset)
	if offset < 0 {
		start = max(fi.Size()-int64(limit), 0)
	}
	b, err := io.ReadAll(io.NewSectionReader(f, start, int64(limit)))
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// WaitFinished blocks until task id has logged its finish event and its
// result is held for Deliver (or the task never started). It also returns
// for a task stopped by Stop. It blocks, so it must not run on the chat's
// event loop; tests use it where reading the finish event from the log
// directly is racy: the state flips before the event is written.
func (m *Manager) WaitFinished(id int) {
	m.mu.Lock()
	j, ok := m.jobs[id]
	m.mu.Unlock()
	if ok {
		<-j.done
	}
}

// Stop cancels running task id. It only cancels: it never logs or waits, so
// the chat's event loop may call it; the task's goroutine logs the finish.
func (m *Manager) Stop(id int) error {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return ErrUnknown
	}
	running, cancel := j.live(), j.cancel
	m.mu.Unlock()
	if !running {
		return fmt.Errorf("task %d is not running", id)
	}
	cancel()
	return nil
}

// StopAll cancels every running task and returns once each has logged its
// finish event. It blocks, so it must not run on the chat's event loop.
func (m *Manager) StopAll() {
	m.mu.Lock()
	var running []*job
	for _, j := range m.jobs {
		if j.live() {
			running = append(running, j)
		}
	}
	m.mu.Unlock()
	for _, j := range running {
		j.cancel()
	}
	for _, j := range running {
		<-j.done
	}
}

// Running counts the tasks still running.
func (m *Manager) Running() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.running()
}

// Waiting counts the researchers parked on an approval.
func (m *Manager) Waiting() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, j := range m.jobs {
		if j.State == StateWaiting {
			n++
		}
	}
	return n
}

func (m *Manager) running() int {
	n := 0
	for _, j := range m.jobs {
		if j.live() {
			n++
		}
	}
	return n
}

// Deliver takes every held result, joined by a blank line, and logs
// task_delivered with via for each; "" and nil when nothing is held. Each
// result goes out once, to whichever caller takes it first.
func (m *Manager) Deliver(via string) (text string, ids []int) {
	return m.deliver(nil, via)
}

// DeliverIDs takes only the held results named in ids (each once, in held
// order), logging task_delivered with via for each; "" and nil when none of
// them is held. The caller runs this on its own goroutine, never inside the
// chat's Update: it logs.
func (m *Manager) DeliverIDs(ids []int, via string) (text string, delivered []int) {
	if len(ids) == 0 {
		return "", nil
	}
	return m.deliver(ids, via)
}

// Held returns a snapshot of the finished results not yet delivered.
func (m *Manager) Held() []core.PendingTask {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]core.PendingTask(nil), m.held...)
}

// deliver takes the held results whose id is in ids (nil: all), logs
// task_delivered with via for each one taken, and returns their texts
// joined by a blank line and their ids in held order.
func (m *Manager) deliver(ids []int, via string) (text string, delivered []int) {
	want := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		want[id] = struct{}{}
	}
	m.mu.Lock()
	var taken []core.PendingTask
	if len(want) == 0 {
		taken, m.held = m.held, nil
	} else {
		kept := m.held[:0]
		for _, h := range m.held {
			if _, ok := want[h.ID]; ok {
				taken = append(taken, h)
				continue
			}
			kept = append(kept, h)
		}
		m.held = kept
	}
	m.mu.Unlock()
	if len(taken) == 0 {
		return "", nil
	}
	texts := make([]string, len(taken))
	for i, h := range taken {
		texts[i], delivered = h.Text, append(delivered, h.ID)
		// Best effort: the result has already left the held list.
		_ = m.log.Append(core.EvTaskDelivered, core.TaskDelivered{ID: h.ID, Via: via})
	}
	return strings.Join(texts, "\n\n"), delivered
}

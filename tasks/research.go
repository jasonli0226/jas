package tasks

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/providers"
)

const kindResearch = "research"

// ResearchTokens is a researcher's token budget.
const ResearchTokens = 200_000

// maxResearchLabel bounds a researcher's label, in runes.
const maxResearchLabel = 80

// ErrNoResearch refuses a researcher when no factory is configured.
var ErrNoResearch = errors.New("researchers are unavailable in this session")

// ResearchSpec is what the factory gets for one researcher.
type ResearchSpec struct {
	ID         int
	EventsPath string     // <Dir>/<n>.events.jsonl
	Waiting    func(bool) // the gate reports a parked approval opening/closing
}

// Researcher is a started researcher session and how to close it.
type Researcher struct {
	Session *core.Session
	Close   func(status string, code int) error // closes the session and its log
}

// StartResearch starts a read-only researcher on prompt and returns at once.
// It refuses with ErrLimit while MaxRunning tasks run, and with
// ErrNoResearch when the manager has no researcher factory.
func (m *Manager) StartResearch(prompt, by string) (Task, error) {
	if m.research == nil {
		return Task{}, ErrNoResearch
	}
	j, ctx, err := m.reserve(kindResearch, prompt, researchLabel(prompt, m.redact), by, 0)
	if err != nil {
		return Task{}, err
	}
	r, err := m.openResearcher(j)
	if err == nil {
		err = os.MkdirAll(m.dir, 0o700)
		if err == nil {
			err = m.log.Append(core.EvTaskStarted, core.TaskStarted{
				ID: j.ID, Kind: j.Kind, Label: j.Label, By: j.By, Log: j.LogPath,
			})
		}
		if err != nil {
			_ = r.Close("failed", core.ExitFailure)
		}
	}
	if err != nil {
		m.unreserve(j)
		return Task{}, err
	}
	m.mu.Lock()
	j.sess = r.Session
	m.mu.Unlock()
	go m.runResearch(ctx, j, r)
	return m.snapshot(j), nil
}

// openResearcher builds j's session through the factory.
func (m *Manager) openResearcher(j *job) (Researcher, error) {
	if err := os.MkdirAll(m.dir, 0o700); err != nil {
		return Researcher{}, fmt.Errorf("task log: %w", err)
	}
	r, err := m.research(ResearchSpec{
		ID:         j.ID,
		EventsPath: filepath.Join(m.dir, strconv.Itoa(j.ID)+".events.jsonl"),
		Waiting:    func(w bool) { m.setWaiting(j, w) },
	})
	if err != nil {
		return Researcher{}, fmt.Errorf("researcher: %w", err)
	}
	return r, nil
}

// setWaiting moves a live researcher between running and waiting; once it
// has ended it does nothing.
func (m *Manager) setWaiting(j *job, waiting bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case waiting && j.State == StateRunning:
		j.State = StateWaiting
	case !waiting && j.State == StateWaiting:
		j.State = StateRunning
	}
}

// Steer queues text for running researcher id; it reaches the model after
// its next tool results. It never blocks.
func (m *Manager) Steer(id int, text string) error {
	m.mu.Lock()
	j, ok := m.jobs[id]
	if !ok {
		m.mu.Unlock()
		return ErrUnknown
	}
	sess, live := j.sess, j.live()
	m.mu.Unlock()
	if j.Kind != kindResearch || sess == nil || !live {
		return fmt.Errorf("task %d is not a running researcher", id)
	}
	sess.Steer(text)
	return nil
}

// researchLabel is the first non-empty line of prompt, redacted and cut.
func researchLabel(prompt string, redact func(string) string) string {
	for _, line := range strings.Split(prompt, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		line = redact(line)
		if utf8.RuneCountInString(line) > maxResearchLabel {
			line = string([]rune(line)[:maxResearchLabel])
		}
		return line
	}
	return ""
}

// runResearch runs the researcher to its end, writes its report, logs
// task_finished and holds the result for Deliver, in run's order.
func (m *Manager) runResearch(ctx context.Context, j *job, r Researcher) {
	defer close(j.done)
	res, sendErr := r.Session.Send(ctx, j.command)
	state, reason := researchState(ctx, res, sendErr)
	report := res.Final
	if report == "" {
		report = lastAssistantText(r.Session.Messages())
	}
	_ = r.Close(res.Status, res.Code)
	j.cancel()
	report = m.redact(report)
	writeErr := os.WriteFile(j.LogPath, []byte(report), 0o600)

	t := m.snapshot(j)
	t.State, t.Ended = state, m.now()
	text := researchResult(t, reason, report, writeErr, m.policy.OutputLimit(), m.redact)
	m.mu.Lock()
	j.State, j.Ended = t.State, t.Ended
	m.mu.Unlock()
	_ = m.log.Append(core.EvTaskFinished, core.TaskFinished{
		ID: t.ID, Kind: t.Kind, State: string(t.State), Reason: reason,
		DurationMS: t.Ended.Sub(t.Started).Milliseconds(),
		InTokens:   res.Usage.PromptTokens, OutTokens: res.Usage.CompletionTokens,
		Result: text,
	})
	m.mu.Lock()
	m.held = append(m.held, core.PendingTask{ID: t.ID, Text: text})
	m.mu.Unlock()
}

// researchState maps a researcher's turn to a task state and a failure
// reason. There is no timeout, so timed_out never applies.
func researchState(ctx context.Context, res core.TurnResult, err error) (State, string) {
	switch {
	case ctx.Err() != nil:
		return StateStopped, ""
	case err != nil:
		return StateFailed, "event log"
	case res.Status == "ok":
		return StateDone, ""
	default:
		return StateFailed, res.Reason
	}
}

// lastAssistantText is the text of the last assistant message that has any.
func lastAssistantText(msgs []providers.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role != providers.RoleAssistant {
			continue
		}
		var parts []string
		for _, b := range msgs[i].Content {
			if b.Type == providers.BlockText && strings.TrimSpace(b.Text) != "" {
				parts = append(parts, b.Text)
			}
		}
		if len(parts) > 0 {
			return strings.Join(parts, "\n")
		}
	}
	return ""
}

// researchResult is what Deliver hands the agent for a finished researcher:
// a header line, the untrusted-data note, then the report (already
// redacted, as written to its file) cut to limit bytes. A cut names the
// byte offset in the report file where task_output reads on.
//
//	[background task #2 finished: research `map the auth flow` · done · 41s]
//	[… rest in task_output 2 from offset 32768]
func researchResult(t Task, reason, report string, writeErr error, limit int, redact func(string) string) string {
	head := fmt.Sprintf("[background task #%d finished: %s `%s` · %s", t.ID, t.Kind, core.Sanitize(redact(t.Label)), t.State)
	if reason != "" {
		head += " · " + core.Sanitize(redact(reason))
	}
	head += " · " + formatDuration(t.Ended.Sub(t.Started)) + "]"
	if writeErr != nil {
		head += "\n[could not write the report: " + core.Sanitize(redact(writeErr.Error())) + "]"
	}
	body := "\n" + UntrustedNote
	lead := len(report) - len(strings.TrimLeftFunc(report, unicode.IsSpace))
	report = strings.TrimSpace(report)
	if report == "" {
		return head + body + "\n(no report)"
	}
	if len(report) > limit {
		n := limit
		for n > 0 && !utf8.RuneStart(report[n]) {
			n--
		}
		report = report[:n]
		head += fmt.Sprintf("\n[… rest in task_output %d from offset %d]", t.ID, lead+n)
	}
	return head + body + "\n" + core.SanitizeText(report)
}

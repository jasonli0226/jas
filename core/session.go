package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jasonli0226/jas-agent/providers"
)

// steerSep joins queued steering texts into one user message.
const steerSep = "\n\n"

// SessionConfig is everything a Session needs. Log should be the same log the
// Executor writes to (wrap it with NewUILog to show events in a UI).
type SessionConfig struct {
	Provider providers.Provider
	Model    string
	System   string
	Exec     *Executor
	Log      EventLog
	UI       UI
	MaxTurns int            // per user message; <=0 → DefaultMaxTurns
	Budget   *Budget        // nil = no context budget
	Compact  *CompactConfig // nil: compaction off (jas run)
	Meta     map[string]any // merged into session_started / session_resumed
	// MaxOutput is sent as each model request's max_tokens; 0 omits it.
	MaxOutput int
	// ReasoningEffort caps a reasoning model's thinking ("", "off",
	// "low", "medium", "high"); "" omits the control entirely.
	ReasoningEffort string
	// Tokens caps total tokens: each request reserves its estimate first and
	// the session stops with exit 7 when that would cross the cap. nil = none.
	Tokens *TokenPool
	// Inject, if set, is called after each tool-results message is pushed and
	// before the next request. Non-empty text is appended to that message as a
	// text block and logged as an injected event with meta merged in. Never
	// called after a final answer; independent of the steering queue.
	Inject func() (text string, meta map[string]any)
	// LoopStop watches each user message for a repeated call with the same
	// result and for denials in a row: a note in the tool results first,
	// then the message ends as stuck (stuck.go). The chat and jas run set
	// it; dream and researchers, which reread the same notes, do not.
	LoopStop bool
	// WrapUp turns the request that would hit MaxTurns or Tokens into a last
	// one that asks for the final answer with tools off (see wrapup.go).
	WrapUp bool
	// Timeout is the run's wall-clock cap, the same duration the caller
	// applies to ctx. With WrapUp, the session sends the wrap-up request
	// once the time left drops below wrapTimeReserve, instead of being cut
	// off mid-turn with no answer. 0 = unknown (no reserve).
	Timeout time.Duration
}

// TurnResult describes how one user message (one Send, or the last steering
// message it picked up) ended.
type TurnResult struct {
	Status string // "ok" | "context_full" | "turn_cap" | "approval_needed" | "interrupted" | "failed" | "budget_exceeded" | "output_cap"
	Code   int    // the Exit* code jas run would exit with
	Reason string
	// Pool names the token pool that refused a request when Reason is
	// "tokens", so a caller with chained pools can tell which cap was hit.
	Pool  string
	Turns int // model requests for this user message
	Usage providers.Usage
	Final string
}

// Session holds a conversation across user messages. Send, SetModel, SetSystem,
// Messages and Close must not overlap; Steer is safe from any goroutine. The
// chat (tui) runs Send on its own goroutine and refuses /new, /model, /resume
// and /reload until it returns, so the other calls never run during a Send and
// need no mutex of their own; only the model is shared beyond that: Model
// and SetModel take s.mu, so Model is safe from any goroutine (a researcher
// starting reads the chat's current model).
type Session struct {
	c        SessionConfig
	model    string // written under mu, so Model is safe from any goroutine
	title    string
	messages []providers.Message
	ids      []string        // event id per message; "" for tool results
	turns    int             // session total, for session_ended
	usage    providers.Usage // session total, for session_ended
	logErr   error           // first event-log failure in the current Send
	closed   bool
	reason   string // reason of the last non-ok turn, for session_ended
	pool     string // pool that refused the current user message, if any
	// shownCap is the turn cap named in turn_cap reasons: c.MaxTurns, kept
	// when a jas run fix round lowers c.MaxTurns to the turns left.
	shownCap int

	pendingShell []ShellRun // from the replay; read once by the chat at resume

	mu    sync.Mutex
	queue []string // steering texts not yet delivered
}

// msgState is the per-user-message part of a Send.
type msgState struct {
	turns      int
	usage      providers.Usage // the sum over the turn's LLM calls
	lastPrompt int             // the last usage-bearing request's prompt tokens (#315)
	final      string
	finish     string // finish_reason of the latest reply
	stuck      *stuckDetector
	stop       string // the loop stop's reason, once it calls one
}

// NewSession starts a session and writes session_started.
func NewSession(c SessionConfig) (*Session, error) {
	s := newSession(c)
	if err := s.open(EvSessionStarted); err != nil {
		return nil, err
	}
	return s, nil
}

// ResumeSession continues a replayed conversation and writes session_resumed
// to c.Log, which should be the reopened log of the same file. System and
// Model come from c, never from the file: the caller rebuilds the system
// prompt from current trust and picks the model with ResumeModel.
func ResumeSession(c SessionConfig, st ReplayState) (*Session, error) {
	s := newSession(c)
	s.title = st.Title
	s.pendingShell = slices.Clone(st.PendingShell)
	s.messages = slices.Clone(st.Messages)
	s.ids = make([]string, len(s.messages))
	copy(s.ids, st.MessageIDs)
	if err := s.open(EvSessionResumed); err != nil {
		return nil, err
	}
	// Give each orphaned call a real result so the file stays consistent and
	// a later Replay doesn't synthesize it again.
	for _, c := range st.Interrupted {
		s.note(s.c.Log.Append(EvToolResult, map[string]any{
			"call_id": c.ID, "tool": c.Tool, "status": c.Status, "output": c.Output,
		}))
	}
	s.note(s.c.Log.Sync())
	// Replay restores full tool outputs; re-stub them before the first
	// budget check, or a long session could never be resumed.
	s.elide()
	if s.logErr != nil {
		return nil, s.logErr
	}
	return s, nil
}

// open writes the session's opening event with Meta merged and the model.
func (s *Session) open(typ string) error {
	data := map[string]any{}
	maps.Copy(data, s.c.Meta)
	data["model"] = s.model
	if err := s.c.Log.AppendSync(typ, data); err != nil {
		return fmt.Errorf("event log: %w", err)
	}
	return nil
}

// newSession applies defaults without logging, so a resume path can seed
// messages and write its own opening event.
func newSession(c SessionConfig) *Session {
	if c.MaxTurns <= 0 {
		c.MaxTurns = DefaultMaxTurns
	}
	if c.UI == nil {
		c.UI = NewQuietUI()
	}
	if c.Budget != nil && c.Exec != nil {
		c.Budget.Overhead = PromptOverhead(c.System, c.Exec.Reg.Specs())
	}
	return &Session{c: c, model: c.Model, shownCap: c.MaxTurns}
}

// Send adds a user message and runs the agent loop until a final answer, the
// per-message turn cap, an error, or cancellation. Steering text queued while
// it runs is delivered after tool results, or as a new user message if the
// model answers first. The returned error is an event-log failure, already
// reflected in the result.
func (s *Session) Send(ctx context.Context, text string) (TurnResult, error) {
	if s.closed {
		return TurnResult{}, errors.New("session closed")
	}
	s.logErr = nil
	m := s.begin(text, false)
	for {
		status, code, reason := s.loop(ctx, m)
		if status == endOK && s.logErr == nil && ctx.Err() == nil { // a cancelled run leaves steering queued
			if steer := s.drain(); steer != "" {
				s.endTurn(m, status, code, reason)
				m = s.begin(steer, true)
				continue
			}
		}
		res := s.endTurn(m, status, code, reason)
		return res, s.logErr
	}
}

// begin appends a user message and logs user_message and turn_started.
func (s *Session) begin(text string, steer bool) *msgState {
	s.pool = ""
	s.addUser(text, steer)
	s.note(s.c.Log.Append(EvTurnStarted, map[string]any{}))
	return &msgState{}
}

func (s *Session) addUser(text string, steer bool) {
	content := []providers.ContentBlock{{Type: providers.BlockText, Text: text}}
	data := map[string]any{"content": toWire(content)}
	if steer {
		data["steer"] = true
	}
	id, err := s.c.Log.AppendID(EvUserMessage, data)
	s.note(err)
	if n := len(s.messages); n > 0 && plainUser(s.messages[n-1]) {
		// A resumed session whose last turn never reached the model: one
		// user message, not two in a row (some APIs refuse that).
		s.messages[n-1].Content = append(slices.Clone(s.messages[n-1].Content), content...)
		return
	}
	s.push(providers.Message{Role: providers.RoleUser, Content: content}, id)
}

// plainUser reports whether m is a user message without tool results, which
// a following user message can be merged into.
func plainUser(m providers.Message) bool {
	if m.Role != providers.RoleUser {
		return false
	}
	for _, b := range m.Content {
		if b.Type == providers.BlockToolResult {
			return false
		}
	}
	return true
}

// push appends a message with the id of its event ("" if it has none).
func (s *Session) push(msg providers.Message, id string) {
	s.messages = append(s.messages, msg)
	s.ids = append(s.ids, id)
}

// endTurn writes turn_ended. A log failure turns an otherwise clean turn into
// a failure.
func (s *Session) endTurn(m *msgState, status string, code int, reason string) TurnResult {
	if code == ExitOK && s.logErr != nil {
		status, code, reason = endFailed, ExitFailure, "event log failure"
	}
	s.note(s.c.Log.AppendSync(EvTurnEnded, map[string]any{
		"status": status, "exit_code": code, "reason": reason, "turns": m.turns,
		"prompt_tokens": m.usage.PromptTokens, "completion_tokens": m.usage.CompletionTokens,
		"prompt_tokens_last": m.lastPrompt, // the last request's prompt size (#315)
	}))
	if code == ExitOK && s.logErr != nil { // only turn_ended itself failed
		status, code, reason = endFailed, ExitFailure, "event log failure"
	}
	s.reason = ""
	if code != ExitOK {
		s.reason = reason
	}
	return TurnResult{Status: status, Code: code, Reason: reason, Pool: s.pool, Turns: m.turns, Usage: m.usage, Final: m.final}
}

// Steer queues text for delivery at the next point the loop can take it.
func (s *Session) Steer(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.queue = append(s.queue, text)
}

// TakeSteering empties the steering queue and returns its texts in order, so
// a caller that stops the run can put them back in the input box.
func (s *Session) TakeSteering() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	q := s.queue
	s.queue = nil
	return q
}

// drain empties the steering queue, returning its texts joined.
func (s *Session) drain() string {
	return strings.Join(s.TakeSteering(), steerSep)
}

// Messages returns a copy of the conversation history.
func (s *Session) Messages() []providers.Message {
	return slices.Clone(s.messages)
}

// MessageIDs returns the event id of each message, aligned with Messages; ""
// for tool-results messages.
func (s *Session) MessageIDs() []string {
	return slices.Clone(s.ids)
}

// SetModel switches the model for later requests and logs model_changed. The
// switch happens even if logging fails; the log error is returned.
func (s *Session) SetModel(model string) error {
	s.mu.Lock()
	s.model = model
	s.mu.Unlock()
	data := map[string]any{"model": model}
	for _, k := range []string{"provider", "base_url"} { // a switch stays on the session's endpoint
		if v, ok := s.c.Meta[k]; ok {
			data[k] = v
		}
	}
	if err := s.c.Log.Append(EvModelChanged, data); err != nil {
		return fmt.Errorf("event log: %w", err)
	}
	return nil
}

// Model is the model later requests use. Unlike SetModel it is safe from
// any goroutine (a background researcher reads the chat's current model).
func (s *Session) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

// maxTitleRunes caps a session title, like the picker's first-message line.
const maxTitleRunes = 80

// SetTitle names the session and logs session_titled; "" clears the name.
// The title is folded to one line and capped. Like SetModel it takes effect
// even if logging fails; the log error is returned.
func (s *Session) SetTitle(title string) error {
	s.title = NormalizeTitle(title)
	if err := s.c.Log.Append(EvSessionTitled, map[string]any{"title": s.title}); err != nil {
		return fmt.Errorf("event log: %w", err)
	}
	return nil
}

// Title is the session's current title, "" when none is set.
func (s *Session) Title() string { return s.title }

// System is the current system prompt sent with each request.
func (s *Session) System() string { return s.c.System }

// SetSystem replaces the system prompt for later requests, refreshes the
// budget overhead from the new text, and logs context_reloaded. meta is
// merged into the event (for example context_files after /reload). Like
// SetModel it takes effect even if logging fails; the log error is returned.
func (s *Session) SetSystem(system string, meta map[string]any) error {
	s.c.System = system
	if s.c.Budget != nil && s.c.Exec != nil {
		s.c.Budget.Overhead = PromptOverhead(system, s.c.Exec.Reg.Specs())
	}
	data := map[string]any{"bytes": len(system)}
	maps.Copy(data, meta)
	if err := s.c.Log.Append(EvContextReloaded, data); err != nil {
		return fmt.Errorf("event log: %w", err)
	}
	return nil
}

// Executor is the session's executor (nil when it has none), for a
// /reload that rewires its tools, protect rules and post-write hook. Like
// the other setters it is changed only between turns.
func (s *Session) Executor() *Executor { return s.c.Exec }

// SetReadRoots replaces the executor's extra read roots (skill directories
// after /reload). A nil executor is a no-op.
func (s *Session) SetReadRoots(roots []string) {
	if s.c.Exec == nil {
		return
	}
	s.c.Exec.Policy.ReadRoots = slices.Clone(roots)
}

// SetProfileSkills replaces the executor's profile read exceptions (the
// active profile's skills directory and its ancestors' inherited ones)
// after a profile switch. A nil executor is a no-op.
func (s *Session) SetProfileSkills(dir string, inherited []string) {
	if s.c.Exec == nil {
		return
	}
	s.c.Exec.Policy.ProfileSkills = dir
	s.c.Exec.Policy.InheritedSkills = slices.Clone(inherited)
}

// SetProfileMemory replaces the executor's profile memory directory after a
// profile switch. A nil executor is a no-op.
func (s *Session) SetProfileMemory(dir string) {
	if s.c.Exec == nil {
		return
	}
	s.c.Exec.Policy.ProfileMemory = dir
}

// LogProfileChanged logs profile_changed with data (from, to, the reloaded
// context files and skills, settings deferred to /new).
func (s *Session) LogProfileChanged(data map[string]any) error {
	if err := s.c.Log.Append(EvProfileChanged, data); err != nil {
		return fmt.Errorf("event log: %w", err)
	}
	return nil
}

// NormalizeTitle collapses whitespace to single spaces and cuts the title to
// maxTitleRunes.
func NormalizeTitle(title string) string {
	rs := []rune(strings.Join(strings.Fields(title), " "))
	if len(rs) > maxTitleRunes {
		rs = rs[:maxTitleRunes]
	}
	return string(rs)
}

// Close writes session_ended with session totals. Later calls do nothing.
func (s *Session) Close(status string, code int) error {
	if s.closed {
		return nil
	}
	s.closed = true
	ev := map[string]any{
		"status": status, "exit_code": code, "turns": s.turns,
		"prompt_tokens": s.usage.PromptTokens, "completion_tokens": s.usage.CompletionTokens,
	}
	if code != ExitOK && s.reason != "" {
		ev["reason"] = s.reason
	}
	if err := s.c.Log.AppendSync(EvSessionEnded, ev); err != nil {
		return fmt.Errorf("event log: %w", err)
	}
	return nil
}

// turnCapReason is the reason of a turn_cap stop.
func (s *Session) turnCapReason() string {
	return fmt.Sprintf("turn cap of %d reached", s.shownCap)
}

// note records the first event-log failure.
func (s *Session) note(err error) {
	if err != nil && s.logErr == nil {
		s.logErr = fmt.Errorf("event log: %w", err)
	}
}

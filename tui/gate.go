package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
)

// Messages the gate posts to the chat.
type (
	// approvalMsg opens the approval prompt; the chat sends the user's answer
	// on reply, which is buffered so the send never blocks.
	approvalMsg struct {
		prompt string
		header string     // "<tool> <path>" above the diff
		diff   *core.Diff // nil: nothing to show
		reply  chan<- string
		task   int  // 0: the main session; else the researcher's task id
		always bool // the prompt offers always: the answer can keep a grant
	}
	// noticeMsg is a dim line for scrollback.
	noticeMsg struct{ s string }
)

// noGrantNotice answers "always" on a call no grant can cover.
const noGrantNotice = "this command can't get an always grant; allowed once"

// mustAskNotice answers "always" on a must-ask call (core.MustAsk).
const mustAskNotice = "this call always asks; allowed once"

// Gate is the chat's core.Gate. Gated calls not covered by a session grant
// are put to the user as an inline prompt. One Gate lives as long as the
// chat, so it is shared by every session the chat opens.
type Gate struct {
	windows bool
	redact  func(string) string // applied to every prompt and notice
	send    func(tea.Msg)
	ask     chan struct{} // holds a token while a prompt is open

	mu     sync.Mutex // guards level and grants
	level  core.Level
	grants *core.Grants
}

var _ core.Gate = (*Gate)(nil)

// NewGate returns a gate at level that posts prompts and notices with send,
// masked by redact (nil is identity).
func NewGate(level core.Level, windows bool, redact func(string) string, send func(tea.Msg)) *Gate {
	if redact == nil {
		redact = func(s string) string { return s }
	}
	return &Gate{
		windows: windows, redact: redact, send: send, ask: make(chan struct{}, 1),
		level: level, grants: core.NewGrants(windows),
	}
}

// Level returns the approval level.
func (g *Gate) Level() core.Level {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.level
}

// SetLevel changes the approval level; grants are kept.
func (g *Gate) SetLevel(level core.Level) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.level = level
}

// Reset clears every grant and sets the level.
func (g *Gate) Reset(level core.Level) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.level, g.grants = level, core.NewGrants(g.windows)
}

// Grants returns the session's always grants.
func (g *Gate) Grants() *core.Grants {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.grants
}

// covered reports whether t needs no prompt: its level does not gate it, or
// a session grant covers it. A must-ask call is covered only by a grant for
// its skill folder (core.MustAskSkill); other must-ask calls always ask.
func (g *Gate) covered(t core.Tool, args json.RawMessage) bool {
	if !core.Gated(g.Level(), t) {
		return true
	}
	if core.MustAsk(t) {
		dir := core.MustAskSkill(t)
		return dir != "" && g.Grants().CoversSkill(dir)
	}
	return g.Grants().Covers(t.Name(), args)
}

// Allow implements core.Gate. It returns on ctx done even while another
// call's prompt is open.
func (g *Gate) Allow(ctx context.Context, t core.Tool, args json.RawMessage, preview func() *core.Diff) (core.Decision, error) {
	if g.covered(t, args) {
		return core.AutoGranted, nil
	}
	select {
	case g.ask <- struct{}{}:
	case <-ctx.Done():
		return core.Denied, ctx.Err()
	}
	defer func() { <-g.ask }()
	// An answer to the prompt we waited behind may have granted this call.
	if g.covered(t, args) {
		return core.AutoGranted, nil
	}
	msg, reply := g.approval(t, args, preview)
	g.send(msg)
	select {
	case <-ctx.Done():
		return core.Denied, ctx.Err()
	case text := <-reply:
		return g.decide(t, args, text), nil
	}
}

// approval builds the prompt for a gated call and the channel its answer
// arrives on: the one place prompt text is redacted and sanitized.
func (g *Gate) approval(t core.Tool, args json.RawMessage, preview func() *core.Diff) (approvalMsg, chan string) {
	var (
		diff   *core.Diff
		header string
	)
	if preview != nil {
		diff = preview()
	}
	if diff != nil {
		header = core.Sanitize(g.redact(t.Name())) + " " + core.Sanitize(g.redact(diff.Path))
	}
	reply := make(chan string, 1)
	always := g.canKeep(t, args)
	choices := "[y/N]"
	if always {
		choices = "[y/N/always]"
	}
	return approvalMsg{
		prompt: fmt.Sprintf("approve %s: %s? %s", core.Sanitize(g.redact(t.Name())), core.SummarizeToolRedacted(t, g.redactArgs(args), g.redact), choices),
		header: header,
		diff:   diff,
		reply:  reply,
		always: always,
	}, reply
}

// canKeep reports whether answering always to t can record a grant, the
// same cases decide records one in: a skill-folder must-ask call, or a call
// Grants.Add accepts that is not must-ask.
func (g *Gate) canKeep(t core.Tool, args json.RawMessage) bool {
	if core.MustAskSkill(t) != "" {
		return true
	}
	return !core.MustAsk(t) && g.Grants().CanAdd(t.Name(), args)
}

// decide turns the user's answer into a decision, recording an always grant.
func (g *Gate) decide(t core.Tool, args json.RawMessage, text string) core.Decision {
	switch classifyReply(text) {
	case replyYes:
		return core.Granted
	case replyAlways:
		if dir := core.MustAskSkill(t); dir != "" {
			grant := g.Grants().AddSkill(dir)
			g.send(noticeMsg{g.redact("always: " + grant + " (write/edit in this skill until jas quits)")})
		} else if core.MustAsk(t) {
			g.send(noticeMsg{mustAskNotice})
		} else if grant, ok := g.Grants().Add(t.Name(), args); ok {
			g.send(noticeMsg{g.redact("always: " + core.Sanitize(grant) + " (covers any arguments)")})
		} else {
			g.send(noticeMsg{g.redact(noGrantNotice)})
		}
		return core.Granted
	}
	return core.Denied
}

// reply is what an answer to an approval prompt means.
type reply int

const (
	replyNo     reply = iota // n, no or empty: deny
	replyYes                 // y or yes: allow once
	replyAlways              // a or always: allow and add a standing grant
	replyFree                // anything else: deny, and the chat steers with it
)

// classifyReply is the one place approval answers are read.
func classifyReply(text string) reply {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "", "n", "no":
		return replyNo
	case "y", "yes":
		return replyYes
	case "a", "always":
		return replyAlways
	}
	return replyFree
}

// replySteers reports whether an answer to the prompt is free text: a
// denial whose text is also queued for the model as steering.
func replySteers(text string) bool { return classifyReply(text) == replyFree }

// redactArgs redacts a call's raw arguments before they are summarized (and
// sanitized) for a prompt: redact first, then sanitize, as the chat does. A
// redaction marker holds no quotes or backslashes, so the JSON stays valid.
func (g *Gate) redactArgs(args json.RawMessage) json.RawMessage {
	return json.RawMessage(g.redact(string(args)))
}

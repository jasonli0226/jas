package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/jasonli0226/jas-agent/providers"
)

// This file is one Send's per-turn machinery: the agent loop, one turn (one
// provider round-trip plus its tool calls) and the request plumbing that
// streams it.

func (s *Session) loop(ctx context.Context, m *msgState) (status string, code int, reason string) {
	for m.turns < s.c.MaxTurns {
		if ctx.Err() != nil {
			return s.ctxEnd(ctx)
		}
		m.turns++
		s.turns++
		done, st, code, reason := s.turn(ctx, m)
		if done {
			return st, code, reason
		}
	}
	return endTurnCap, ExitTurnCap, s.turnCapReason()
}

// turn runs one provider round-trip plus its tool calls. done reports that the
// user message is finished (successfully or not).
func (s *Session) turn(ctx context.Context, m *msgState) (done bool, status string, code int, reason string) {
	c := s.c
	if done, st, code, reason := s.autoCompact(ctx); done {
		return true, st, code, reason
	}
	if c.Budget != nil && c.Budget.WouldExceed(s.messages) {
		return true, endContextFull, ExitContextFull, "context window full"
	}
	w := s.stuckWrapUp(m)
	if w == nil && m.stop != "" { // stuck without WrapUp: end here
		return true, endTurnCap, ExitTurnCap, m.stop
	}
	if w == nil {
		w = s.turnWrapUp(m)
	}
	if w == nil {
		w = s.earlyWrapUp()
	}
	if w == nil {
		w = s.timeWrapUp(ctx)
	}
	msg, uses, err := s.request(ctx, m, w)
	if tw := s.tokenWrapUp(err); w == nil && tw != nil {
		w = tw
		msg, uses, err = s.request(ctx, m, w)
	}
	if done, st, code, reason := s.budgetStopped(err); done {
		return true, st, code, reason
	}
	if err != nil && s.retryAfterOverflow(ctx, err) {
		_, cerr := s.Compact(ctx, "")
		if done, st, code, reason := s.compactFailed(ctx, cerr); done {
			return true, st, code, reason
		}
		msg, uses, err = s.request(ctx, m, w)
		if done, st, code, reason := s.budgetStopped(err); done {
			return true, st, code, reason
		}
		if errors.Is(err, providers.ErrContextLength) {
			return true, endContextFull, ExitContextFull, reasonFullAfterCompact
		}
	}
	if err != nil {
		return s.streamFailed(ctx, err, msg, uses)
	}

	// A reply cut off at the output cap is not an answer, though it has no
	// tool calls (#194).
	cut := len(uses) == 0 && m.finish == finishLength
	if w != nil && cut && w.reason == wrapTokens {
		return s.wrapCutOff(m, w, msg)
	}
	if w != nil && (!cut || w.reason == wrapStuck) {
		return s.wrapEnd(m, w, msg, uses)
	}
	s.push(msg, s.logAssistant(msg, len(uses) == 0 && !cut, m.finish))
	if cut {
		m.final = textOf(msg)
		return true, endOutputCap, ExitOutputCap, s.outputCapReason()
	}
	if len(uses) == 0 {
		m.final = textOf(msg)
		return true, endOK, ExitOK, ""
	}
	results, statuses, err := c.Exec.RunCalls(ctx, s.messages, uses)
	results = s.watchLoop(m, uses, results, statuses)
	s.push(providers.Message{Role: providers.RoleUser, Content: results}, "")
	if err != nil { // queued steering stays queued for the caller
		if ctx.Err() != nil {
			st, code, reason := s.ctxEnd(ctx)
			return true, st, code, reason
		}
		st, code := classify(err)
		return true, st, code, err.Error()
	}
	if ctx.Err() == nil {
		s.inject()
	}
	// Steering stays queued after a cancel or on the last allowed turn, where
	// no further request would answer it.
	if ctx.Err() == nil && m.turns < c.MaxTurns {
		if steer := s.drain(); steer != "" {
			s.addUser(steer, true)
			m.stop, m.stuck = "", nil // new direction from the user
		}
	}
	s.elide()
	return false, "", 0, ""
}

// watchLoop feeds a tool batch to the loop stop. A note is appended to
// results and logged, so Replay rebuilds the same message; a stop is kept
// on m for the next request.
func (s *Session) watchLoop(m *msgState, uses, results []providers.ContentBlock, statuses []string) []providers.ContentBlock {
	if !s.c.LoopStop {
		return results
	}
	if m.stuck == nil {
		m.stuck = &stuckDetector{}
	}
	v := m.stuck.observe(uses, results, statuses)
	if v.Stop != "" && m.stop == "" {
		m.stop = v.Stop
	}
	if v.Note == "" {
		return results
	}
	s.note(s.c.Log.Append(EvLoopNote, map[string]any{"kind": v.Kind, "count": v.Count, "text": v.Note}))
	return append(results, providers.ContentBlock{Type: providers.BlockText, Text: v.Note})
}

// outputCapReason says which limit cut the reply off: max_output_tokens, or
// the provider's own when none is sent.
func (s *Session) outputCapReason() string {
	if n := s.outputCap(); n > 0 {
		return fmt.Sprintf("reply cut off at max_output_tokens (%d)", n)
	}
	return "reply cut off at the provider's output limit"
}

// inject appends the Inject hook's text to the tool-results message just
// pushed and logs it, so Replay can rebuild the same message.
func (s *Session) inject() {
	if s.c.Inject == nil || len(s.messages) == 0 {
		return
	}
	text, meta := s.c.Inject()
	if text == "" {
		return
	}
	last := len(s.messages) - 1
	msg := s.messages[last]
	msg.Content = append(slices.Clone(msg.Content), providers.ContentBlock{Type: providers.BlockText, Text: text})
	s.messages[last] = msg
	data := map[string]any{}
	maps.Copy(data, meta)
	data["text"] = text
	s.note(s.c.Log.Append(EvInjected, data))
}

// newRequest is the next ordinary request over the current history.
func (s *Session) newRequest() providers.Request {
	return providers.Request{
		Model: s.model, System: s.c.System, Tools: s.c.Exec.Reg.Specs(),
		Messages: slices.Clone(s.messages), MaxTokens: s.outputCap(),
		ReasoningEffort: s.c.ReasoningEffort,
	}
}

// request streams one model request over the current history, showing its
// output and recording its usage. A non-nil w makes it the wrap-up request.
func (s *Session) request(ctx context.Context, m *msgState, w *wrapUp) (providers.Message, []providers.ContentBlock, error) {
	c := s.c
	req := s.newRequest()
	if w != nil {
		req = wrapRequest(req, w)
	}
	est := s.estimate(req)
	res, err := s.reserve(est)
	if err != nil {
		return providers.Message{}, nil, err
	}
	if w != nil {
		s.note(c.Log.Append(EvWrapUp, map[string]any{"reason": w.reason, "max_tokens": req.MaxTokens}))
	}
	stream, errc := c.Provider.Stream(ctx, req)
	var (
		acc   providers.Accumulator
		usage *providers.Usage
	)
	for ev := range stream {
		if ev.Reasoning != "" {
			c.UI.Reasoning(ev.Reasoning)
		}
		if ev.Text != "" {
			c.UI.Text(ev.Text)
		}
		if ev.Usage != nil {
			usage = ev.Usage
		}
		acc.Add(ev)
	}
	streamErr := <-errc
	if usage != nil {
		res.SettleUsage(*usage)
	} else {
		res.Settle(est)
	}
	if usage != nil {
		s.recordUsage(m, *usage)
		if c.Budget != nil {
			c.Budget.Observe(usage.PromptTokens, len(req.Messages))
		}
	}
	m.finish = acc.FinishReason()
	msg, uses, doneErr := acc.Done()
	if streamErr == nil && doneErr != nil {
		streamErr = doneErr
	}
	return msg, uses, streamErr
}

// elide replaces old tool results with stubs when the budget says so.
func (s *Session) elide() {
	if s.c.Budget == nil {
		return
	}
	msgs, st := s.c.Budget.MaybeElide(s.messages)
	if st == nil {
		return
	}
	s.messages = msgs
	s.note(s.c.Log.Append(EvElided, map[string]any{
		"count": st.Count, "tokens_before": st.TokensBefore, "tokens_after": st.TokensAfter,
	}))
}

// streamFailed maps a provider error to an exit. On cancellation, tool calls
// accumulated so far get synthesized cancelled results (design §3 rule 4).
func (s *Session) streamFailed(ctx context.Context, err error, msg providers.Message, uses []providers.ContentBlock) (bool, string, int, string) {
	switch {
	case ctx.Err() != nil || errors.Is(err, context.Canceled):
		if len(uses) > 0 {
			s.push(msg, s.logAssistant(msg, false, ""))
			s.push(providers.Message{Role: providers.RoleUser, Content: s.cancelUses(uses)}, "")
		}
		st, code, reason := s.ctxEnd(ctx)
		return true, st, code, reason
	case errors.Is(err, providers.ErrContextLength):
		return true, endContextFull, ExitContextFull, "context window full"
	default:
		return true, endFailed, ExitFailure, "provider: " + err.Error()
	}
}

func (s *Session) cancelUses(uses []providers.ContentBlock) []providers.ContentBlock {
	out := make([]providers.ContentBlock, len(uses))
	for i, u := range uses {
		out[i] = providers.ContentBlock{Type: providers.BlockToolResult, ToolUseID: u.ToolUseID, Text: cancelledOutput, IsError: true}
		s.note(s.c.Log.Append(EvToolResult, map[string]any{
			"call_id": u.ToolUseID, "tool": u.Name, "status": statusCancelled, "output": cancelledOutput,
		}))
	}
	s.note(s.c.Log.Sync())
	return out
}

func (s *Session) recordUsage(m *msgState, u providers.Usage) {
	m.usage = addUsage(m.usage, u)
	m.lastPrompt = u.PromptTokens // the turn's last usage-bearing request (#315)
	s.usage = addUsage(s.usage, u)
	s.note(s.c.Log.Append(EvUsage, map[string]any{
		"prompt_tokens": u.PromptTokens, "completion_tokens": u.CompletionTokens, "cached_tokens": u.CachedTokens,
	}))
}

func addUsage(a, b providers.Usage) providers.Usage {
	a.PromptTokens += b.PromptTokens
	a.CompletionTokens += b.CompletionTokens
	a.CachedTokens += b.CachedTokens
	return a
}

// logAssistant logs msg and returns its event id ("" if the append failed).
// finish is the reply's finish_reason, logged when known.
func (s *Session) logAssistant(msg providers.Message, final bool, finish string) string {
	data := map[string]any{"text": textOf(msg), "final": final, "content": toWire(msg.Content)}
	if finish != "" {
		data["finish_reason"] = finish
	}
	id, err := s.c.Log.AppendID(EvAssistantMessage, data)
	s.note(err)
	return id
}

package core

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jasonli0226/jas-agent/providers"
)

// DefaultMaxTurns is used when MaxTurns is not positive.
const DefaultMaxTurns = 50

// session_ended statuses.
const (
	endOK             = "ok"
	endContextFull    = "context_full"
	endTurnCap        = "turn_cap"
	endApprovalNeeded = "approval_needed"
	endInterrupted    = "interrupted"
	endFailed         = "failed"
	endBudget         = "budget_exceeded"
	endOutputCap      = "output_cap"
)

// finishLength is the finish_reason of a reply cut off at max_tokens.
const finishLength = "length"

// Budget-stop reasons (session_ended / turn_ended reason for exit 7).
const (
	reasonTokens  = "tokens"
	reasonTimeout = "timeout"
)

// RunConfig is everything Run needs. Log should be the same log the Executor
// writes to (wrap it with NewUILog to show events in a UI).
type RunConfig struct {
	Provider        providers.Provider
	Model           string
	Prompt          string
	System          string
	Exec            *Executor
	Log             EventLog
	UI              UI
	MaxTurns        int
	Budget          *Budget        // nil = no context budget
	SessionMeta     map[string]any // merged into session_started
	MaxOutput       int            // max_tokens per model request; 0 omits it
	ReasoningEffort string         // caps a reasoning model's thinking; "" omits it
	Tokens          *TokenPool     // nil = no token cap
	Compact         *CompactConfig // nil = compaction off (the jas run default)
	WrapUp          bool           // ask for a final answer at the turn or token cap
	LoopStop        bool           // note, then stop, a repeated call or denial streak
	// Timeout is the run's wall-clock cap, the same duration the caller
	// applies to ctx. With WrapUp, the session holds back a reserve of it
	// and sends the wrap-up request once the time left drops below that
	// reserve, instead of being cut off mid-turn with no answer.
	Timeout time.Duration
	// Check, when set, runs after a successful answer (round 1) and after
	// the fix round (round 2). failed on round 1 sends fix as one more user
	// message on the same session, within the turns left; failed on round 2
	// exits ExitUnmet. nil = no check (jas run without a scenario check).
	Check func(ctx context.Context, round int) (fix string, failed bool)
	// CheckCmd names the check in the ExitUnmet reason.
	CheckCmd string
}

// Summary describes a finished run.
type Summary struct {
	Turns int
	Usage providers.Usage
	Final string
	// Messages is the final conversation history, for inspection.
	Messages []providers.Message
}

// Run drives one prompt through a fresh Session: session_started, one Send,
// session_ended. It returns an *ExitError for any non-zero exit code.
func Run(ctx context.Context, c RunConfig) (Summary, error) {
	sess, err := NewSession(SessionConfig{
		Provider: c.Provider, Model: c.Model, System: c.System, Exec: c.Exec,
		Log: c.Log, UI: c.UI, MaxTurns: c.MaxTurns, Budget: c.Budget, Meta: c.SessionMeta, MaxOutput: c.MaxOutput, ReasoningEffort: c.ReasoningEffort, Tokens: c.Tokens, Compact: c.Compact, WrapUp: c.WrapUp, Timeout: c.Timeout, LoopStop: c.LoopStop,
	})
	if err != nil {
		return Summary{}, err
	}
	res, sendErr := sess.Send(ctx, c.Prompt)
	sum := Summary{Turns: res.Turns, Usage: res.Usage, Final: res.Final}
	end := outcome{status: res.Status, code: res.Code, reason: res.Reason}
	if c.Check != nil && res.Code == ExitOK && sendErr == nil {
		var fixed bool
		end, fixed, sendErr = sess.checkRounds(ctx, c)
		if fixed {
			sum = Summary{Turns: sess.turns, Usage: sess.usage, Final: end.final}
		}
	}
	closeErr := sess.Close(end.status, end.code)
	sum.Messages = sess.Messages()
	return finish(sum, end.code, end.reason, errors.Join(sendErr, closeErr))
}

// outcome is how a run ends: session_ended's status, code and reason, and
// the fix round's final answer when there was one.
type outcome struct {
	status, reason, final string
	code                  int
}

// checkRounds runs c.Check after a successful Send: on a round-1 failure
// it sends the fix text within the turns left, then checks again. fixed
// reports that the fix round ran (its answer is end.final).
func (s *Session) checkRounds(ctx context.Context, c RunConfig) (end outcome, fixed bool, err error) {
	fix, failed := c.Check(ctx, 1)
	if !failed {
		return outcome{status: endOK}, false, nil
	}
	if ctx.Err() != nil { // --timeout or Ctrl-C cut the check off: no fix round
		return s.stopWith(s.ctxEnd(ctx)), false, s.logErr
	}
	left := s.c.MaxTurns - s.turns
	if left <= 0 {
		return s.stopWith(endTurnCap, ExitTurnCap, s.turnCapReason()), false, nil
	}
	s.c.MaxTurns = left
	res, err := s.Send(ctx, fix)
	end = outcome{status: res.Status, code: res.Code, reason: res.Reason, final: res.Final}
	if res.Code != ExitOK || err != nil {
		return end, true, err
	}
	if _, failed = c.Check(ctx, 2); !failed {
		return end, true, nil
	}
	if ctx.Err() != nil { // the check was cut off by --timeout or Ctrl-C
		out := s.stopWith(s.ctxEnd(ctx))
		out.final = res.Final
		return out, true, s.logErr
	}
	out := s.stopWith(endFailed, ExitUnmet, "check failed after the fix round: "+c.CheckCmd)
	out.final = res.Final
	return out, true, nil
}

// stopWith ends the run outside a Send: session_ended reports reason.
func (s *Session) stopWith(status string, code int, reason string) outcome {
	s.reason = reason
	return outcome{status: status, code: code, reason: reason}
}

func textOf(m providers.Message) string {
	var b strings.Builder
	for _, blk := range m.Content {
		if blk.Type == providers.BlockText {
			b.WriteString(blk.Text)
		}
	}
	return b.String()
}

// classify maps an Executor error to a session status and exit code.
func classify(err error) (string, int) {
	var ee *ExitError
	switch {
	case errors.Is(err, context.Canceled):
		return endInterrupted, ExitInterrupted
	case errors.As(err, &ee):
		if ee.Code == ExitApprovalNeeded {
			return endApprovalNeeded, ee.Code
		}
		return endFailed, ee.Code
	default:
		return endFailed, ExitFailure
	}
}

// finish converts a non-zero code to an *ExitError. A log failure turns an
// otherwise clean run into exit 1; for other codes it is joined to the
// returned error so errors.Is finds it.
func finish(sum Summary, code int, reason string, logErr error) (Summary, error) {
	if code == ExitOK && logErr != nil {
		code, reason = ExitFailure, "event log failure"
	}
	if code == ExitOK {
		return sum, nil
	}
	ee := &ExitError{Code: code, Reason: reason}
	if logErr != nil {
		return sum, errors.Join(ee, logErr)
	}
	return sum, ee
}

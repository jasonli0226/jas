package tools

import (
	"fmt"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
)

// writeLimitResult refuses a write or edit outside ExecPolicy.Writes. The
// result is marked Denied so the executor records status "denied".
func writeLimitResult(path string) core.Result {
	return core.Result{
		Output:  fmt.Sprintf("write limit: %s is outside this part's writable paths", path),
		IsError: true,
		Denied:  true,
	}
}

// protectResult refuses a write or edit to a path in ExecPolicy.Protect. The
// executor refuses first; this covers callers without it.
func protectResult(p core.ExecPolicy, full string) (core.Result, bool) {
	rule, ok := p.ProtectedBy(full)
	if !ok {
		return core.Result{}, false
	}
	rel, _ := p.RelPath(full)
	return core.Result{Output: core.ProtectMessage(rel, rule), IsError: true, Denied: true}, true
}

// policyResult is a policy refusal of what, marked Denied (#340).
func policyResult(what string) core.Result {
	return core.Result{Output: "denied by policy: " + what + "; " + core.PolicyRetryHint, IsError: true, Denied: true}
}

// pathErrResult is the result for a path the policy could not resolve: a
// policy refusal, or an ordinary error.
func pathErrResult(err error) core.Result {
	if core.IsPolicyRefusal(err) {
		return policyResult(err.Error())
	}
	return core.Result{Output: err.Error(), IsError: true}
}

func errResult(format string, a ...any) (core.Result, error) {
	return core.Result{Output: fmt.Sprintf(format, a...), IsError: true}, nil
}

const redactedRegionMsg = "region contains redacted content; re-read the file and edit around the redacted value"

// refuseRedacted refuses a mutation whose text carries a redaction marker
// (the model would otherwise persist "[REDACTED:...]" over the real value),
// unless the file matches redact_skip_paths.
func refuseRedacted(p core.ExecPolicy, full string, texts ...string) (core.Result, bool) {
	if p.RedactSkipped(full) {
		return core.Result{}, false
	}
	for _, t := range texts {
		if strings.Contains(t, core.RedactedMarker) {
			return core.Result{Output: redactedRegionMsg, IsError: true}, true
		}
	}
	return core.Result{}, false
}

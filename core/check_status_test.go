package core

import (
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// TestCheckFixMessage_Status covers the could-not-run and timeout cases:
// the fix prompt must not report "exit -1" for a check that did not run,
// matching checkFailedNotice (cmd/jas/run_check.go).
func TestCheckFixMessage_Status(t *testing.T) {
	cases := []struct {
		r    CheckResult
		want string
	}{
		{CheckResult{ExitCode: 1, Output: "FAIL"}, "exit 1"},
		{CheckResult{ExitCode: -1, Output: ""}, "could not run"},
		{CheckResult{ExitCode: -1, TimedOut: true, Output: ""}, "timed out"},
	}
	for _, c := range cases {
		msg := CheckFixMessage("go test ./...", c.r, nil)
		assert.Contains(t, msg, "("+c.want+")")
	}
}

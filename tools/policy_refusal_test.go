package tools

import (
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
)

// assertPolicyRefusal checks a result is a terminal policy refusal (#340).
func assertPolicyRefusal(t *testing.T, r core.Result) {
	t.Helper()
	assert.Eq(t, r.IsError, true)
	assert.Eq(t, r.Denied, true)
	if !strings.HasPrefix(r.Output, "denied by policy: ") {
		t.Fatalf("output = %q", r.Output)
	}
	assert.Contains(t, r.Output, "do not retry")
}

// Path tools refuse a path outside the project as a policy denial, so the
// executor logs status denied and the model reads it as a wall, not a typo.
func TestPathTools_OutsideRootIsDenied(t *testing.T) {
	p := policy(t)
	for _, c := range []struct {
		tool core.Tool
		args string
	}{
		{Read{}, `{"path":"../x"}`},
		{Ls{}, `{"path":"../x"}`},
		{Grep{}, `{"pattern":"a","path":"../x"}`},
		{Write{}, `{"path":"../x","content":"a"}`},
		{Edit{}, `{"path":"../x","old_string":"a","new_string":"b"}`},
	} {
		r := call(t, c.tool, p, c.args)
		assertPolicyRefusal(t, r)
		assert.Contains(t, r.Output, "outside project root")
	}
}

// A path under the deny floor is a policy denial too.
func TestRead_DenyFloorIsDenied(t *testing.T) {
	p := policy(t)
	write(t, p, ".env", "SECRET=1")
	assertPolicyRefusal(t, call(t, Read{}, p, `{"path":".env"}`))
}

// A file that is not there is an ordinary error, not a denial.
func TestRead_MissingIsNotDenied(t *testing.T) {
	r := call(t, Read{}, policy(t), `{"path":"missing.txt"}`)
	assert.Eq(t, r.IsError, true)
	assert.Eq(t, r.Denied, false)
}

func TestShell_BlockedIsDenied(t *testing.T) {
	r := call(t, Shell{}, policy(t), shellArgs(t, "printenv", 0))
	assertPolicyRefusal(t, r)
	assert.Eq(t, r.Output, BlockedMessage)
	assert.NotContains(t, r.Output, "best-effort")
}

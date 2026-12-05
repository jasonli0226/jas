package tools

import (
	"encoding/json"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// shellArgs builds the JSON arguments for a shell tool call.
func shellArgs(t *testing.T, cmd string, timeout int) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"command": cmd, "timeout_seconds": timeout})
	assert.NoErr(t, err)
	return string(b)
}

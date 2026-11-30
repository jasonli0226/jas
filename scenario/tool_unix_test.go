//go:build unix

package scenario

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
)

func TestTool_RunsInRoot(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	assert.NoErr(t, err)
	tl := NewTool(map[string]Tool{"build": {Run: "pwd"}}, true)
	r := callTool(t, tl, core.ExecPolicy{Root: root}, `{"name":"build"}`)
	assert.Eq(t, r.IsError, false)
	assert.Eq(t, strings.TrimSpace(r.Output), root)
}

func TestTool_Timeout(t *testing.T) {
	tl := NewTool(map[string]Tool{"slow": {Run: "sleep 5", Timeout: time.Second}}, true)
	r := callTool(t, tl, core.ExecPolicy{Root: t.TempDir()}, `{"name":"slow"}`)
	assert.Eq(t, r.IsError, true)
	assert.Contains(t, r.Output, "[timed out after 1s]")
}

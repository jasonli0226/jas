//go:build unix

package tasks

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
)

func callTool(t *testing.T, m *Manager, name, args string) core.Result {
	t.Helper()
	for _, tl := range Tools(m) {
		if tl.Name() == name {
			r, err := tl.Call(context.Background(), m.policy, json.RawMessage(args))
			assert.NoErr(t, err)
			return r
		}
	}
	t.Fatalf("no tool %s", name)
	return core.Result{}
}

func TestTaskShell_StartsAndReports(t *testing.T) {
	m, _ := newManager(t)
	r := callTool(t, m, "task_shell", `{"command":"echo hi"}`)
	assert.Eq(t, r.IsError, false)
	if !strings.HasPrefix(r.Output, "started task #1 (shell)") {
		t.Fatalf("output %q", r.Output)
	}
	waitIdle(t, m, 5*time.Second)
	st := callTool(t, m, "task_status", `{}`)
	assert.Contains(t, st.Output, "#1 shell")
	assert.Contains(t, st.Output, "echo hi")
}

func TestTaskStatus_None(t *testing.T) {
	m, _ := newManager(t)
	assert.Eq(t, callTool(t, m, "task_status", `{}`).Output, "no background tasks")
}

func TestTaskShell_BlockedNeverStarts(t *testing.T) {
	m, log := newManager(t, func(c *Config) { c.Policy.Deny = []string{"/tmp/x"} })
	r := callTool(t, m, "task_shell", `{"command":"rm -rf /tmp/x"}`)
	assert.Eq(t, r.Denied, true)
	assert.Eq(t, r.IsError, true)
	assert.Eq(t, m.Running(), 0)
	assert.Eq(t, len(log.of(core.EvTaskStarted)), 0)
}

func TestTaskShell_EmptyRefused(t *testing.T) {
	m, _ := newManager(t)
	assert.Eq(t, callTool(t, m, "task_shell", `{"command":"  "}`).IsError, true)
}

func TestTaskShell_NegativeTimeoutRefused(t *testing.T) {
	m, log := newManager(t)
	r := callTool(t, m, "task_shell", `{"command":"echo hi","timeout_seconds":-1}`)
	assert.Eq(t, r.IsError, true)
	assert.Eq(t, len(log.of(core.EvTaskStarted)), 0)
}

func TestTaskOutput_TailAndOffset(t *testing.T) {
	m, _ := newManager(t, func(c *Config) { c.Policy.MaxOutput = 1000 })
	callTool(t, m, "task_shell", `{"command":"printf 'a%.0s' $(seq 1 3000)"}`)
	waitIdle(t, m, 5*time.Second)
	r := callTool(t, m, "task_output", `{"id":1}`)
	assert.Eq(t, r.IsError, false)
	if len(r.Output) == 0 || len(r.Output) > 1000 {
		t.Fatalf("len %d", len(r.Output))
	}
	r = callTool(t, m, "task_output", `{"id":1,"offset":0,"limit":10}`)
	assert.Eq(t, r.Output, "aaaaaaaaaa")
	r = callTool(t, m, "task_output", `{"id":1,"offset":0,"limit":999999}`)
	if len(r.Output) > 1000 {
		t.Fatalf("limit not capped: %d", len(r.Output))
	}
}

func TestTaskOutput_UnknownID(t *testing.T) {
	m, _ := newManager(t)
	r := callTool(t, m, "task_output", `{"id":9}`)
	assert.Eq(t, r.IsError, true)
	assert.Contains(t, r.Output, "9")
}

func TestTaskStop_UnknownID(t *testing.T) {
	m, _ := newManager(t)
	r := callTool(t, m, "task_stop", `{"id":7}`)
	assert.Eq(t, r.IsError, true)
	assert.Contains(t, r.Output, "7")
}

func TestTaskStop_RunningThenFinished(t *testing.T) {
	m, _ := newManager(t)
	callTool(t, m, "task_shell", `{"command":"sleep 30"}`)
	r := callTool(t, m, "task_stop", `{"id":1}`)
	assert.Eq(t, r.IsError, false)
	assert.Eq(t, r.Output, "stopping task #1")
	waitIdle(t, m, 5*time.Second)
	assert.Eq(t, callTool(t, m, "task_stop", `{"id":1}`).IsError, true)
}

func TestTools_Kinds(t *testing.T) {
	m, _ := newManager(t)
	want := []struct {
		name string
		kind core.Kind
	}{{"task_shell", core.Mutating}, {"task_status", core.ReadOnly}, {"task_output", core.ReadOnly}, {"task_stop", core.Mutating}}
	got := Tools(m)
	assert.Eq(t, len(got), len(want))
	for i, w := range want {
		assert.Eq(t, got[i].Name(), w.name)
		assert.Eq(t, got[i].Kind(), w.kind)
		if !json.Valid(got[i].Schema()) {
			t.Fatalf("%s schema invalid", w.name)
		}
	}
}

package core

import (
	"encoding/json"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// CanAdd answers what Add would, without recording a grant (#320).
func TestGrants_CanAdd(t *testing.T) {
	cases := []struct {
		tool string
		args json.RawMessage
		want bool
	}{
		{"shell", shellArgs("go test ./..."), true},
		{"task_shell", shellArgs("git commit -m x"), true},
		{"shell", shellArgs("go test | tee x"), false},
		{"shell", shellArgs("make"), false},
		{"shell", shellArgs("rm -rf x"), false},
		{"edit", json.RawMessage(`{"path":"a"}`), true},
		{"write", json.RawMessage(`{"path":"a","path":"b"}`), false},
		{"project", json.RawMessage(`{"name":"ship"}`), true},
		{"project", json.RawMessage(`{}`), false},
		{"read", json.RawMessage(`{"path":"a"}`), false},
	}
	for _, c := range cases {
		g := NewGrants(false)
		assert.Eq(t, g.CanAdd(c.tool, c.args), c.want)
		_, ok := g.Add(c.tool, c.args)
		assert.Eq(t, ok, c.want)
	}
	g := NewGrants(false)
	g.CanAdd("shell", shellArgs("go test"))
	assert.Eq(t, len(g.List()), 0)
}

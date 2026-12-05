package main

import (
	"bufio"
	"io"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// chooseAgents asks which agent targets to install into, with a numbered
// list. No --agent flag and a TTY means the picker; a given --agent, or no
// TTY, means both without asking.
func TestSkillCmd_ChooseAgents(t *testing.T) {
	cases := []struct {
		name string
		in   string // stdin the user "types"
		want []string
	}{
		{"empty input keeps default both", "\n", []string{"agents", "claude-code"}},
		{"both", "2\n", []string{"agents", "claude-code"}},
		{"agents only", "1\n", []string{"agents"}},
		{"claude-code only", "3\n", []string{"claude-code"}},
		{"unknown then valid", "9\n1\n", []string{"agents"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// The prompts go to a discard writer: stderr here is the test
			// runner's log, and chooser noise once read as a TTY failure.
			got, err := chooseAgents(bufio.NewReader(strings.NewReader(tc.in)), io.Discard, true)
			assert.NoErr(t, err)
			assert.Eq(t, strings.Join(got, ","), strings.Join(tc.want, ","))
		})
	}
}

// Without a TTY there is no question: both targets, default behavior.
func TestSkillCmd_ChooseAgentsNoTTY(t *testing.T) {
	got, err := chooseAgents(bufio.NewReader(strings.NewReader("")), io.Discard, false)
	assert.NoErr(t, err)
	assert.Eq(t, strings.Join(got, ","), "agents,claude-code")
}

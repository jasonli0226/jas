package tui

import (
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

// The first-approval tip mentions always only on a prompt that offers it
// (#320).
func TestHints_ApprovalTipFollowsPrompt(t *testing.T) {
	c := newTestChatOpts(t, newTestBackend(t), hintsOn())
	c.m.openApproval(approvalMsg{prompt: "approve shell: make? [y/N]", reply: make(chan string, 1)})
	assert.NotContains(t, c.statusHint(), "always")
	assert.Contains(t, c.statusHint(), "y allows once")

	c = newTestChatOpts(t, newTestBackend(t), hintsOn())
	c.m.openApproval(approvalMsg{prompt: "approve shell: go test? [y/N/always]", reply: make(chan string, 1), always: true})
	assert.Contains(t, c.statusHint(), "a or always allows matching calls until jas quits")
}

// A command typed at a prompt without always is told only y or N.
func TestApproval_CommandHintFollowsPrompt(t *testing.T) {
	c := newTestChatOpts(t, newTestBackend(t), Options{})
	c.m.openApproval(approvalMsg{prompt: "approve shell: make? [y/N]", reply: make(chan string, 1)})
	c.submit("/help")
	assert.Eq(t, c.statusHint(), "answer the approval first (y or N); commands work after")
}

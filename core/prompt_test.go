package core_test

import (
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
)

// The base prompt tells the model a policy refusal is final (#340).
func TestBasePrompt_PolicyLine(t *testing.T) {
	assert.Contains(t, core.BasePrompt, "do not try to work around a denial")
}

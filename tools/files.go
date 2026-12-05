package tools

import "github.com/jasonli0226/jas-agent/core"

// ReadOnly returns the read-only tools: read, ls, grep.
func ReadOnly() []core.Tool {
	return []core.Tool{Read{}, Ls{}, Grep{}}
}

// Mutating returns the mutating tools: write, edit, shell.
func Mutating() []core.Tool {
	return []core.Tool{Write{}, Edit{}, Shell{}}
}

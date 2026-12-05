package settings

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Defaults (design §3 "Tool execution policy").
const (
	DefaultMaxTurns          = 50
	DefaultMaxToolOutput     = 32768
	DefaultElideAt           = "0.6"
	DefaultCachedTokenWeight = "0.1" // share of a cached prompt token charged against token budgets
	DefaultKeepToolResults   = 6
	DefaultApprove           = "never"
	DefaultCompactReserve    = 16384 // matches core.DefaultCompactReserve
	DefaultCompactKeep       = 20000 // matches core.DefaultCompactKeep
	DefaultMaxOutputTokens   = 16000
	DefaultContextMaxTokens  = 256000 // the window elision and compaction see on bigger models (#333)

	homeDirName = ".jas"
)

// Home returns $JAS_HOME, else ~/.jas. It returns "" if neither can be found.
func Home() string {
	if h := os.Getenv("JAS_HOME"); h != "" {
		return h
	}
	uh, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(uh, homeDirName)
}

// KeySpec describes one setting.
type KeySpec struct {
	Name     string
	Default  string
	Options  []string // closed set for /settings picker; empty = free-text
	Validate func(string) error
	Flag     bool // a per-run --<name> flag exists
}

// EnvName is the JAS_<K> variable for the key.
func (k KeySpec) EnvName() string {
	return "JAS_" + strings.ToUpper(k.Name)
}

// Keys lists every plain setting. models.<name>.context_window is a pattern
// handled by File.Set.
var Keys = []KeySpec{
	{Name: "profile", Default: DefaultProfile, Validate: ValidProfileName, Flag: true},
	{Name: "provider", Options: []string{"openrouter", "ollama", "custom"}, Validate: oneOf("openrouter", "ollama", "custom"), Flag: true},
	{Name: "model", Validate: nonEmpty, Flag: true},
	{Name: "base_url", Validate: validURL, Flag: true},
	{Name: "approve", Default: DefaultApprove, Options: []string{"never", "shell", "mutating"}, Validate: oneOf("never", "shell", "mutating"), Flag: true},
	{Name: "max_turns", Default: strconv.Itoa(DefaultMaxTurns), Validate: positiveInt, Flag: true},
	{Name: "max_tool_output", Default: strconv.Itoa(DefaultMaxToolOutput), Validate: positiveInt},
	{Name: "elide_at", Default: DefaultElideAt, Validate: fractionOpen},
	{Name: "context_max_tokens", Default: strconv.Itoa(DefaultContextMaxTokens), Validate: nonNegativeInt}, // 0 = no cap
	{Name: "cached_token_weight", Default: DefaultCachedTokenWeight, Validate: fractionOpen},
	{Name: "keep_tool_results", Default: strconv.Itoa(DefaultKeepToolResults), Validate: nonNegativeInt},
	{Name: "redact_skip_paths", Validate: anyValue},
	{Name: "compact_reserve_tokens", Default: strconv.Itoa(DefaultCompactReserve), Validate: positiveInt},
	{Name: "compact_keep_tokens", Default: strconv.Itoa(DefaultCompactKeep), Validate: positiveInt},
	{Name: "compact_model", Validate: anyValue},                                                                                           // "" = the session's model
	{Name: "max_output_tokens", Default: strconv.Itoa(DefaultMaxOutputTokens), Validate: nonNegativeInt, Flag: true},                      // 0 = omit max_tokens
	{Name: "reasoning_effort", Options: []string{"off", "low", "medium", "high"}, Validate: emptyOrOneOf("off", "low", "medium", "high")}, // "" = omit; a reasoning model left uncontrolled can burn tens of thousands of hidden thinking tokens per request
	{Name: "prompt_cache", Default: "auto", Options: []string{"auto", "on", "off"}, Validate: oneOf("auto", "on", "off")},                 // cache_control markers: auto = Claude, or Gemini on OpenRouter
	{Name: "web_tools", Default: "false", Options: []string{"true", "false"}, Validate: oneOf("true", "false")},                           // opt-in web_fetch + web_search (§12.1)
	{Name: "search_base_url", Validate: emptyOrURL},
	{Name: "hints", Default: "true", Options: []string{"true", "false"}, Validate: oneOf("true", "false")},                            // one-time chat tips                                                                  // optional SearXNG root for web_search
	{Name: "memory", Default: "on", Options: []string{"on", "read", "off"}, Validate: oneOf("on", "read", "off")},                     // profile memory (memory.ResolveMode)
	{Name: "scenario_check", Default: "off", Options: []string{"off", "turn"}, Validate: oneOf("off", "turn")},                        // the chat checks after a turn that changed files
	{Name: "auto_continue_tasks", Default: "ask", Options: []string{"ask", "auto", "never"}, Validate: oneOf("ask", "auto", "never")}, // what the chat does when a background task finishes while it is idle
}

// LookupKey finds a plain key spec by name.
func LookupKey(name string) (KeySpec, bool) {
	for _, k := range Keys {
		if k.Name == name {
			return k, true
		}
	}
	return KeySpec{}, false
}

// Source says which layer supplied a value.

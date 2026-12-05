package settings

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
)

// Presets maps a provider to its base URL.
var Presets = map[string]string{
	ProviderOpenRouter: "https://openrouter.ai/api/v1",
	ProviderOllama:     "http://localhost:11434/v1",
}

// Run is the typed view of Effective that `jas run` consumes.
type Run struct {
	Provider          string // never empty: "custom" when unset
	Model, BaseURL    string
	Approve           string
	MaxTurns          int
	MaxToolOutput     int
	ElideAt           float64
	ContextMaxTokens  int     // the window elision and compaction see; 0 = the model's window
	CachedTokenWeight float64 // share of a cached prompt token charged against token budgets
	KeepToolResults   int
	RedactSkipPaths   []string
	CompactReserve    int
	CompactKeep       int
	CompactModel      string   // "" = the session's model
	MaxOutputTokens   int      // sent as max_tokens on every model request
	ReasoningEffort   string   // "" = omit; off|low|medium|high caps a reasoning model's thinking
	Hints             bool     // one-time chat tips that teach a command when it would help
	PromptCache       string   // auto|on|off: when requests carry prompt cache markers
	ScenarioCheck     string   // off|turn: the chat runs the scenario check after a turn that changed files
	AutoContinue      string   // ask|auto|never: the chat's move when a background task finishes while it is idle
	WebTools          bool     // enable web_fetch + web_search
	SearchBaseURL     string   // optional SearXNG root for web_search
	Warnings          []string // resolution notes the caller prints (e.g. a vendor-shadowing provider)
}

// providersFile rebuilds the stored provider map from the keys Resolve
// injected, as a File whose ResolveModel resolves model refs.
func (e Effective) providersFile() File {
	f := File{Providers: map[string]ProviderEntry{}}
	for k, v := range e {
		if name, ok := providerKey(k); ok {
			f.Providers[name] = ProviderEntry{BaseURL: v.Raw} // an empty URL still counts as configured: ResolveModel fails loudly
		}
	}
	return f
}

// Build validates e and returns typed settings. Missing model or base_url
// yields an error naming the setting and how to set it. A qualified model
// reference ("openrouter/z-ai/glm-5.3") picks its provider, which supplies
// the base URL and the auth name.
func (e Effective) Build() (Run, error) {
	if err := e.Validate(); err != nil {
		return Run{}, err
	}
	r := Run{
		Provider: e["provider"].Raw, Model: e["model"].Raw, BaseURL: e["base_url"].Raw,
		Approve: e.SessionApprove(), CompactModel: e["compact_model"].Raw,
		WebTools: e["web_tools"].Raw == "true", SearchBaseURL: strings.TrimSpace(e["search_base_url"].Raw),
	}
	if r.Provider == "" {
		r.Provider = ProviderCustom
	}
	r.BaseURL = e["base_url"].Raw
	var rerr error
	pf := e.providersFile()
	if w := pf.VendorShadowWarning(r.Model, r.Provider); w != "" {
		r.Warnings = append(r.Warnings, w)
	}
	r.Provider, r.BaseURL, r.Model, rerr = pf.ResolveModel(r.Model, r.Provider, r.BaseURL)
	if rerr != nil {
		return r, rerr
	}
	if r.Model == "" {
		return r, fmt.Errorf("missing model: run `jas config set model z-ai/glm-5.3`, set JAS_MODEL, or pass --model")
	}
	if r.BaseURL == "" {
		return r, fmt.Errorf("missing base_url: run `jas config set base_url https://host/v1`, set JAS_BASE_URL, pass --base-url, or choose a provider with `jas config set provider openrouter`")
	}
	r.MaxTurns, _ = strconv.Atoi(e["max_turns"].Raw)
	r.MaxToolOutput, _ = strconv.Atoi(e["max_tool_output"].Raw)
	r.KeepToolResults, _ = strconv.Atoi(e["keep_tool_results"].Raw)
	r.ElideAt, _ = strconv.ParseFloat(e["elide_at"].Raw, 64)
	r.ContextMaxTokens, _ = strconv.Atoi(e["context_max_tokens"].Raw)
	r.CachedTokenWeight, _ = strconv.ParseFloat(e["cached_token_weight"].Raw, 64)
	r.CompactReserve, _ = strconv.Atoi(e["compact_reserve_tokens"].Raw)
	r.CompactKeep, _ = strconv.Atoi(e["compact_keep_tokens"].Raw)
	r.MaxOutputTokens, _ = strconv.Atoi(e["max_output_tokens"].Raw)
	r.ReasoningEffort = e["reasoning_effort"].Raw
	r.Hints = e["hints"].Raw != "false"
	r.PromptCache = cmp.Or(e["prompt_cache"].Raw, "auto")
	r.ScenarioCheck = e["scenario_check"].Raw
	r.AutoContinue = cmp.Or(e["auto_continue_tasks"].Raw, "ask")
	for _, p := range strings.Split(e["redact_skip_paths"].Raw, ",") {
		if p = strings.TrimSpace(p); p != "" {
			r.RedactSkipPaths = append(r.RedactSkipPaths, p)
		}
	}
	return r, nil
}

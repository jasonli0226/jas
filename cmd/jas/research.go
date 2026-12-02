package main

import (
	"errors"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/tasks"
	"github.com/jasonli0226/jas-agent/tools"
)

// researchBrief is the system prompt section that makes a session a
// background researcher.
const researchBrief = "You are a background researcher started from the owner's chat. Research the question you are given using read-only tools and shell. Do not create, edit or delete files. End with a self-contained report that answers the question; it is handed to the main agent as is."

// taskGater is the chat's gate (tui.Gate): it hands out a researcher's gate,
// whose prompts wait until the chat is idle.
type taskGater interface {
	ForTask(id int, waiting func(bool)) core.Gate
}

// researchFactory builds the chat's researcher sessions on prov and the
// model that model returns when each starts (the chat's current one; /model
// never changes the provider, it refuses a switch to another one): read,
// ls, grep, shell (and the web tools when web_tools is on) under the
// chat's policy and redaction, a per-task gate, and an event log of their
// own that is not shown in the chat. Nil when gate cannot park prompts (no
// chat to answer them in): researchers are then unavailable.
func (b *chatBackend) researchFactory(prov providers.Provider, model func() string, gate core.Gate) func(tasks.ResearchSpec) (tasks.Researcher, error) {
	tg, ok := gate.(taskGater)
	if !ok {
		return nil
	}
	return func(spec tasks.ResearchSpec) (tasks.Researcher, error) {
		// red is read under envMu too: SwitchProfile restores *b.e on a
		// failed switch, which rewrites every field of env.
		b.envMu.Lock()
		red, cfg, policy, system := b.e.red, b.e.cfg, b.e.policy, b.e.pc.system
		b.envMu.Unlock()
		log, err := core.OpenEventLog(spec.EventsPath, nil, red.Redact)
		if err != nil {
			return tasks.Researcher{}, err
		}
		toolset := tools.ReadOnly()
		toolset = append(toolset, tools.Shell{})
		if cfg.WebTools {
			toolset = append(toolset, tools.Web(cfg.SearchBaseURL)...)
		}
		exec := &core.Executor{
			Reg:    core.NewRegistry(toolset...),
			Policy: policy, Gate: tg.ForTask(spec.ID, spec.Waiting), Log: log,
			Filter: red.Filter, Redact: red.Redact,
		}
		s, err := core.NewSession(core.SessionConfig{
			Provider: prov, Model: model(), System: core.BuildSystem(system, researchBrief),
			Exec: exec, Log: log, UI: core.NewQuietUI(), MaxTurns: cfg.MaxTurns,
			Meta:      map[string]any{"task_id": spec.ID, "kind": "research"},
			MaxOutput: cfg.MaxOutputTokens, ReasoningEffort: cfg.ReasoningEffort,
			Tokens: researchPool(cfg.CachedTokenWeight),
			WrapUp: true,
		})
		if err != nil {
			return tasks.Researcher{}, errors.Join(err, log.Close())
		}
		return tasks.Researcher{
			Session: s,
			Close: func(status string, code int) error {
				return errors.Join(s.Close(status, code), log.Close())
			},
		}, nil
	}
}

// researchPool is a researcher's own token budget, tasks.ResearchTokens,
// charging cached prompt tokens at cachedWeight like jas run's.
func researchPool(cachedWeight float64) *core.TokenPool {
	return rootPool("research", tasks.ResearchTokens, cachedWeight)
}

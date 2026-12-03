package core

import (
	"context"
	"encoding/json"
	"sort"
	"time"

	"github.com/jasonli0226/jas-agent/providers"
)

// Kind says whether a tool may change state; it decides batching.
type Kind int

const (
	ReadOnly Kind = iota
	Mutating
)

// Result is a tool's output. Errors are results, never Go errors out of the loop.
type Result struct {
	Output  string
	IsError bool
	// Denied marks an error result as a policy refusal; the executor records
	// it with status "denied" rather than "error".
	Denied bool
	Change *Change // display only: never sent to the model or logged as output
}

// Previewer is implemented by mutating tools that can say what a call would
// change without changing anything. A nil Change with a nil error means
// nothing to show.
type Previewer interface {
	Preview(ctx context.Context, p ExecPolicy, args json.RawMessage) (*Change, error)
}

// ExecPolicy is the per-run tool environment. It travels explicitly, so
// sessions in one process never depend on its working directory (no
// os.Chdir).
type ExecPolicy struct {
	Root      string
	MaxOutput int
	// Env lists extra environment variable names shell children inherit,
	// or KEY=VALUE pairs that set a variable. Pairs must come only from
	// trusted code, never from project config: a value
	// could set PATH or LD_PRELOAD.
	Env          []string
	Deny         []string
	RedactSkip   []string // config redact_skip_paths (Task 11)
	ShellTimeout time.Duration
	// ReadRoots are extra symlink-resolved directories (the discovered skill
	// directories) that read-only tools may open; see ResolveRead.
	ReadRoots []string
	// ProfileSkills is the active profile's skills directory as spelled,
	// <jas home>/profiles/<name>/skills; "" disables the read exception.
	// Read-only scopes rooted in it skip JasHomeFloor and HomeDeny for paths
	// inside it, under its spelled and its resolved form (see readRoot and
	// profileLift). Rules: a symlinked $HOME, jas home or profile directory
	// keeps the exception; skills/ itself may link to a folder outside the
	// jas home and ~/.jas (discovery warns that it resolves outside the
	// home); a skills/ that resolves to, inside or above the jas home or
	// ~/.jas (the home, its profiles, another profile's skills) gets no
	// exception and ProfileSkillsIgnored says why. Denied still checks every
	// resolved path against the full floor, so a link inside a skill into
	// the jas home stays denied. Resolve lets writes through only inside
	// the lifted directory (see profileWrite); DeniedToken never lifts.
	ProfileSkills string
	// InheritedSkills are the skills directories of the active profile's
	// ancestors (extends), as spelled, <jas home>/profiles/<name>/skills,
	// nearest parent first; nil disables them. Each is lifted exactly like
	// ProfileSkills, under every rule above and no wider: a refused one is
	// skipped (InheritedSkillsIgnored says why) and the rest stand. Nothing
	// else of an ancestor (memory/, config.json, AGENTS.md) is lifted.
	// InProfileSkills reports writes there too; SharedSkillsOwner names the
	// ancestor that owns one.
	InheritedSkills []string
	// ProfileMemory is the active profile's memory directory as spelled,
	// <jas home>/profiles/<name>/memory; "" disables it. It is lifted
	// through the jas home floor exactly like ProfileSkills, under every
	// rule above (ProfileMemoryIgnored says why a link is refused), and
	// also refused when it resolves to, inside or above any skills lift
	// (own or inherited), so it cannot alias skills; no skills lift ever
	// depends on it. InProfileMemory reports writes there.
	ProfileMemory string
	// HomeDeny is the absolute deny pattern for a moved jas home (also in
	// Deny); the profile read exception lifts it with JasHomeFloor.
	HomeDeny string
	// JasHome is the jas home directory (settingsHome), resolved through
	// symlinks; "" disables the home write lift. Set by cmd/jas's
	// profilePolicy. It lifts writes (Resolve, never reads or the shell
	// filter) into every profile directory <home>/profiles/<name>/ —
	// AGENTS.md, profile.yaml, config.json, skills/ and memory/ of a missing,
	// existing or inactive profile — so an agent can create and fill a
	// profile; every lifted write is put to the user (InProfileHome). A
	// profile directory that resolves to, inside or above the jas home, or
	// anywhere outside <home>/profiles, lifts nothing (liftDir allows a
	// skills/ link outside; the home lift is stricter). The floor still
	// applies inside a lifted profile directory (.env, secrets/**, id_rsa*).
	// Home lifts are consulted only by profileWrite, liftedWrite and
	// InProfileHome: never by lifts (denyMatch, readRoot, ProfileScope), so
	// reads, walks and the shell filter keep the full jas home floor.
	JasHome string
	// liftHome is set only by readRoot/ProfileScope on a read scope rooted
	// inside a profile lift (ProfileSkills, InheritedSkills or
	// ProfileMemory); it lifts all of them.
	liftHome bool
	// homeLift is set only by liftedWrite on a write scope rooted at a home
	// lift (see JasHome): denyMatch drops the jas home patterns inside that
	// lift, and nothing else.
	homeLift []lift
	// projectRoot is the resolved project root on a lifted read scope whose
	// read root lies inside the project; its relative patterns still apply.
	projectRoot string
	// Writes limits where write and edit may change files; nil is
	// unrestricted. See WriteAllowed.
	Writes []WriteRule
	// Protect lists paths write and edit must never change, whatever
	// Writes allows; nil protects nothing. It only adds to the deny floor.
	// See ProtectedBy.
	Protect []ProtectRule
}

// WriteRule restricts writable paths. A path matches a rule when it matches
// every glob in All; a path is writable when any rule matches.
type WriteRule struct{ All []string }

// ProtectRule names a path write and edit must refuse.
type ProtectRule struct {
	Glob       string // root-relative doublestar glob, or an exact path for a generated file
	Regenerate string // non-empty: the path is generated; the refusal names this command
}

// Tool is one capability offered to the model.
type Tool interface {
	Name() string
	Description() string
	Schema() json.RawMessage
	Kind() Kind
	// Call runs the tool. A returned error is turned into an error result.
	Call(ctx context.Context, p ExecPolicy, args json.RawMessage) (Result, error)
}

// Registry is an immutable set of tools keyed by name.
type Registry struct {
	tools map[string]Tool
}

// NewRegistry builds a registry; a later tool replaces an earlier one of the same name.
func NewRegistry(tools ...Tool) *Registry {
	m := make(map[string]Tool, len(tools))
	for _, t := range tools {
		m[t.Name()] = t
	}
	return &Registry{tools: m}
}

// Get looks a tool up by name.
func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

// Replace returns a copy of r with the tool called name swapped for t, or
// removed when t is nil; r itself is unchanged.
func (r *Registry) Replace(name string, t Tool) *Registry {
	m := make(map[string]Tool, len(r.tools)+1)
	for n, tool := range r.tools {
		if n != name {
			m[n] = tool
		}
	}
	if t != nil {
		m[t.Name()] = t
	}
	return &Registry{tools: m}
}

// Specs returns tool specs sorted by name so the prompt prefix is stable.
func (r *Registry) Specs() []providers.ToolSpec {
	specs := make([]providers.ToolSpec, 0, len(r.tools))
	for _, t := range r.tools {
		specs = append(specs, providers.ToolSpec{Name: t.Name(), Description: t.Description(), Schema: t.Schema()})
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].Name < specs[j].Name })
	return specs
}

// Decision is a Gate's verdict on a mutating call.
type Decision string

const (
	Granted Decision = "granted"
	// AutoGranted runs a call nobody was asked about: the approve level does
	// not gate it, or a standing grant covers it. No approval event is
	// logged for it, so approval events mean someone actually decided.
	AutoGranted Decision = "auto"
	Denied      Decision = "denied"
	Unavailable Decision = "unavailable" // approval needed but no way to ask
)

// Gate decides whether a mutating call may run.
type Gate interface {
	// preview, when non-nil, returns the diff the call would make; a gate
	// calls it only when it is about to ask.
	Allow(ctx context.Context, t Tool, args json.RawMessage, preview func() *Diff) (Decision, error)
}

// AllowAll grants everything without asking (slice 1).
type AllowAll struct{}

func (AllowAll) Allow(context.Context, Tool, json.RawMessage, func() *Diff) (Decision, error) {
	return AutoGranted, nil
}

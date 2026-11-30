package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/scenario"
	"github.com/jasonli0226/jas-agent/tools"
)

// scenarioLabelCommands is how many scenario commands the trust prompt lists.
const scenarioLabelCommands = 5

// readScenarioFile returns root's .jas/scenario.yaml, or nil when it does not
// exist. Its commands run, so it joins the trust decision. Any other read
// error (permissions, a directory) returns an empty non-nil file, so the
// scenario still counts as present, and the error naming the file: it must
// not silently disable enforcement.
func readScenarioFile(root string) ([]byte, error) {
	if root == "" {
		return nil, nil
	}
	b, err := os.ReadFile(filepath.Join(root, scenario.File))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return []byte{}, fmt.Errorf("%s: %w", scenario.File, err)
	}
	if b == nil {
		b = []byte{}
	}
	return b, nil
}

// scenarioBytes is readScenarioFile for callers that only hash the file.
func scenarioBytes(root string) []byte {
	b, _ := readScenarioFile(root)
	return b
}

// parseScenario parses raw (nil: no scenario) and stamps its hash.
func parseScenario(raw []byte) (*scenario.Scenario, error) {
	if raw == nil {
		return nil, nil
	}
	s, err := scenario.Parse(raw)
	if err != nil {
		return nil, err
	}
	s.Hash = core.ContentHash(raw)
	return &s, nil
}

// scenarioTrustLabel is the trust prompt's name for the scenario: the file
// and the commands it runs, e.g. ".jas/scenario.yaml (runs: npm test; npm
// run build)", each sanitized, at most scenarioLabelCommands of them. ""
// when raw is nil; an invalid file is labelled so.
func scenarioTrustLabel(raw []byte) string {
	if raw == nil {
		return ""
	}
	s, err := scenario.Parse(raw)
	if err != nil {
		return scenario.File + " (invalid)"
	}
	cmds := s.Commands()
	if len(cmds) == 0 {
		return scenario.File
	}
	shown := make([]string, 0, scenarioLabelCommands)
	for _, c := range cmds[:min(len(cmds), scenarioLabelCommands)] {
		shown = append(shown, core.Sanitize(c))
	}
	list := strings.Join(shown, "; ")
	if n := len(cmds) - len(shown); n > 0 {
		list = fmt.Sprintf("%s and %d more", list, n)
	}
	return scenario.File + " (runs: " + list + ")"
}

// resolveScenario applies the trust decision pt to its scenario: nil when
// there is none or it is untrusted (warned, like farm.yaml), the parse error
// when the trusted file is invalid. warn may be nil when nothing is warned.
func resolveScenario(pt projectTrust, warn func(string)) (*scenario.Scenario, error) {
	switch {
	case pt.scenarioRaw == nil:
		return nil, nil
	case !pt.trusted:
		if warn != nil {
			warn("skipping untrusted " + scenario.File)
		}
		return nil, nil
	case pt.scenarioErr != nil:
		return nil, pt.scenarioErr
	}
	return pt.scenario, nil
}

// invalidScenario is the exit-2 error for a trusted but invalid scenario
// file (jas run, jas farm), nil otherwise.
func (e *env) invalidScenario() error {
	if e.scenarioErr == nil {
		return nil
	}
	return &core.ExitError{Code: core.ExitUsage, Reason: e.scenarioErr.Error()}
}

// farmScenario is the scenario's edit checks and project tool for every
// farm worker and the integrator (the farm's gate asks, so canAsk is true);
// nil, nil without a scenario.
func (e *env) farmScenario() ([]scenario.EditCheck, core.Tool) {
	if e.scenario == nil {
		return nil, nil
	}
	return e.scenario.EditCheck, e.projectTool(true)
}

// scenarioErrNotice is the chat's notice for an invalid scenario file.
func scenarioErrNotice(err error) string {
	return err.Error() + "; this session runs without it"
}

// protectRules are s's protect globs, then its generated paths with their
// regenerate commands; nil without a scenario.
func protectRules(s *scenario.Scenario) []core.ProtectRule {
	if s == nil {
		return nil
	}
	var rules []core.ProtectRule
	for _, g := range s.Protect {
		rules = append(rules, core.ProtectRule{Glob: g})
	}
	for _, g := range s.Generated {
		rules = append(rules, core.ProtectRule{Glob: filepath.ToSlash(g.Path), Regenerate: g.Regenerate})
	}
	return rules
}

// scenarioTools is the session's tool set: the built-in tools, plus the
// scenario's project tool when it names any. canAsk is false for a run no
// one can approve an approve: always tool in.
func (e *env) scenarioTools(canAsk bool) []core.Tool {
	ts := tools.SessionTools(e.cfg.WebTools, e.cfg.SearchBaseURL)
	if t := e.projectTool(canAsk); t != nil {
		ts = append(ts, t)
	}
	return ts
}

// projectTool is the scenario's project tool, nil when it names no tools.
func (e *env) projectTool(canAsk bool) core.Tool {
	if e.scenario == nil {
		return nil
	}
	return scenario.NewTool(e.scenario.Tools, canAsk)
}

// wireScenario sets x's post-write hook to the scenario's edit checks,
// logging to log; nil (no hook) without a scenario or edit checks.
func (e *env) wireScenario(x *core.Executor, log core.EventLog) {
	x.PostWrite = nil
	if e.scenario == nil {
		return
	}
	c := &scenario.EditChecker{
		Checks: e.scenario.EditCheck, Env: tools.ShellEnv(e.policy.Env), Log: log,
		Redact: e.red.Redact, Run: tools.RunShell, Windows: runtime.GOOS == "windows",
	}
	if h := c.Hook(); h != nil {
		x.PostWrite = h
	}
}

// scenarioMeta is the session_started / context_reloaded scenario object,
// nil without a (trusted, valid) scenario.
func (e *env) scenarioMeta() map[string]any {
	if e.scenario == nil {
		return nil
	}
	return map[string]any{
		"path":   filepath.Join(e.root, scenario.File),
		"hash":   e.scenario.Hash,
		"types":  nonNil(e.scenario.Types),
		"stacks": nonNil(e.scenario.Stacks),
	}
}

// nonNil is ss, or an empty list so it logs as [] rather than null.
func nonNil(ss []string) []string {
	if ss == nil {
		return []string{}
	}
	return ss
}

// rewireScenario applies env's scenario to a live chat session after
// /reload or a profile switch: the project tool, the protect rules and the
// edit-check hook (logging to the session's log). It runs from the reload's
// tea.Cmd, between turns.
func (e *env) rewireScenario(s *core.Session) {
	x := s.Executor()
	if x == nil {
		return
	}
	if x.Reg != nil {
		old, _ := x.Reg.Get(scenario.ToolName)
		next := e.projectTool(true)
		dropChangedProjectGrants(x.Gate, old, next)
		x.Reg = x.Reg.Replace(scenario.ToolName, next)
	}
	x.Policy.Protect = slices.Clone(e.policy.Protect)
	e.wireScenario(x, x.Log)
}

// dropChangedProjectGrants drops the gate's project grants (the chat's
// gate holds them) for tools whose command differs between the old and next
// project tool, or that next no longer has: a grant names the tool, and the
// owner approved the old command.
func dropChangedProjectGrants(gate core.Gate, old, next core.Tool) {
	g, ok := gate.(interface{ Grants() *core.Grants })
	if !ok {
		return
	}
	g.Grants().DropProject(func(name string) bool {
		cmd := projectCommand(old, name)
		return cmd != "" && cmd == projectCommand(next, name)
	})
}

// projectCommand is the command the project tool t runs for name, "" when
// t is nil or has no such tool.
func projectCommand(t core.Tool, name string) string {
	c, ok := t.(core.Commander)
	if !ok {
		return ""
	}
	args, err := json.Marshal(map[string]string{"name": name})
	if err != nil {
		return ""
	}
	return c.Command(args)
}

// reloadMeta is m with the profile receipt and the scenario object, for
// context_reloaded.
func (e *env) reloadMeta(m map[string]any) map[string]any {
	if sc := e.scenarioMeta(); sc != nil {
		m["scenario"] = sc
	}
	return e.withProfileReceipt(m)
}

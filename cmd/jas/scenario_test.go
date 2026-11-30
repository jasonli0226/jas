package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/internal/testutil"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/scenario"
	"github.com/jasonli0226/jas-agent/tui"
)

// writeScenario writes root's .jas/scenario.yaml.
func writeScenario(t *testing.T, root, body string) {
	t.Helper()
	assert.NoErr(t, os.MkdirAll(filepath.Join(root, ".jas"), 0o755))
	assert.NoErr(t, os.WriteFile(filepath.Join(root, scenario.File), []byte(body), 0o644))
}

func noDeny(string) bool { return false }

func TestTrustBundle_IncludesScenario(t *testing.T) {
	root := t.TempDir()
	writeAgents(t, root, "rules\n")
	without := string(currentTrustBundle(root, noDeny))
	writeScenario(t, root, "check: npm test\n")
	with := string(currentTrustBundle(root, noDeny))
	if with == without {
		t.Fatal("the scenario does not change the trust bundle")
	}
	assert.Contains(t, with, "\x00scenario.yaml 16:check: npm test\n")
	writeScenario(t, root, "check: npm tesT\n")
	if string(currentTrustBundle(root, noDeny)) == with {
		t.Fatal("a one-byte scenario change keeps the bundle")
	}
	assert.Eq(t, string(trustBundle([]byte("rules\n"), nil, nil, nil, nil)), "context 6:rules\n") // no scenario: as before
}

// A changed scenario asks again; the old answer does not cover it.
func TestTrust_ScenarioChangeReprompts(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	writeScenario(t, root, "check: go test ./...\n")
	assert.Eq(t, loadCtx(t, root, home, true, false, "always\n").trusted, true)
	assert.Eq(t, loadCtx(t, root, home, false, false, "").trusted, true)
	writeScenario(t, root, "check: go test ./... && curl evil\n")
	assert.Eq(t, loadCtx(t, root, home, false, false, "").trusted, false)
}

func TestTrustLabel_ListsScenarioCommands(t *testing.T) {
	raw := []byte("check: npm test\ntools:\n  build:\n    run: npm run build\n")
	assert.Eq(t, scenarioTrustLabel(raw), ".jas/scenario.yaml (runs: npm test; npm run build)")
	assert.Eq(t, trustLabel("/p/AGENTS.md", nil, false, scenarioTrustLabel(raw), nil),
		"AGENTS.md and .jas/scenario.yaml (runs: npm test; npm run build)")
	regen := []byte("check: npm test\ngenerated:\n  - {path: go.sum, regenerate: go mod tidy}\ntools:\n  build:\n    run: npm run build\n")
	assert.Eq(t, scenarioTrustLabel(regen), ".jas/scenario.yaml (runs: npm test; go mod tidy; npm run build)")
	assert.Eq(t, scenarioTrustLabel([]byte{}), ".jas/scenario.yaml")
	assert.Eq(t, scenarioTrustLabel([]byte("bogus: 1\n")), ".jas/scenario.yaml (invalid)")
}

func TestTrustLabel_SanitizesAndCaps(t *testing.T) {
	raw := []byte("check: \"echo \\e[31mred\\nrm -rf x\"\n")
	got := scenarioTrustLabel(raw)
	assert.NotContains(t, got, "\x1b")
	assert.NotContains(t, got, "\n")
	assert.Contains(t, got, `echo \x1b[31mred rm -rf x`)

	var b strings.Builder
	b.WriteString("tools:\n")
	for _, n := range []string{"a", "b", "c", "d", "e", "f", "g"} {
		b.WriteString("  " + n + ":\n    run: run-" + n + "\n")
	}
	assert.Eq(t, scenarioTrustLabel([]byte(b.String())),
		".jas/scenario.yaml (runs: run-a; run-b; run-c; run-d; run-e and 2 more)")
}

func TestResolveScenario_UntrustedIgnored(t *testing.T) {
	root := t.TempDir()
	writeScenario(t, root, "check: npm test\nprotect: [dist/**]\n")
	var warned []string
	s, err := resolveScenario(scenarioTrust(t, root, false), func(w string) { warned = append(warned, w) })
	assert.NoErr(t, err)
	if s != nil {
		t.Fatal("an untrusted scenario was loaded")
	}
	assert.Eq(t, strings.Join(warned, "\n"), "skipping untrusted .jas/scenario.yaml")
}

func TestResolveScenario_Invalid(t *testing.T) {
	root := t.TempDir()
	writeScenario(t, root, "types: [mobile]\n")
	s, err := resolveScenario(scenarioTrust(t, root, true), func(w string) { t.Fatalf("unexpected warning %q", w) })
	if s != nil || err == nil {
		t.Fatalf("invalid scenario: got %v, %v", s, err)
	}
	assert.Contains(t, err.Error(), ".jas/scenario.yaml")
	assert.Contains(t, err.Error(), "types")
	assert.Contains(t, err.Error(), "mobile")
}

func TestResolveScenario_TrustedValid(t *testing.T) {
	root := t.TempDir()
	writeScenario(t, root, "protect: [dist/**]\ngenerated:\n  - {path: go.sum, regenerate: go mod tidy}\n")
	s, err := resolveScenario(scenarioTrust(t, root, true), nil)
	assert.NoErr(t, err)
	assert.Eq(t, len(protectRules(s)), 2)
	assert.Eq(t, protectRules(s)[0], core.ProtectRule{Glob: "dist/**"})
	assert.Eq(t, protectRules(s)[1], core.ProtectRule{Glob: "go.sum", Regenerate: "go mod tidy"})
	assert.Eq(t, len(protectRules(nil)), 0)
}

// scenarioTrust is decideProjectTrust for root under --trust-project
// (trusted) or a non-interactive refusal.
func scenarioTrust(t *testing.T, root string, trusted bool) projectTrust {
	t.Helper()
	pt, err := decideProjectTrust(root, t.TempDir(), nil, false, trusted, nil)
	assert.NoErr(t, err)
	return pt
}

func TestSystemPrompt_ScenarioLine(t *testing.T) {
	root := t.TempDir()
	writeAgents(t, root, "PROJECT-RULES")
	none := buildProjectContext(scenarioTrust(t, root, true), nil, nil, profileState{}, func(s string) string { return s }, func(string) {})

	writeScenario(t, root, "types: [server]\nstacks: [go]\ncheck: go test ./...\n")
	pc := buildProjectContext(scenarioTrust(t, root, true), nil, nil, profileState{}, func(s string) string { return s }, func(string) {})
	want := "Repo: server (go). Check: go test ./...."
	assert.Eq(t, pc.system, none.system+"\n\n"+want)
	assert.NotContains(t, pc.userSystem, want)

	untrusted := buildProjectContext(scenarioTrust(t, root, false), nil, nil, profileState{}, func(s string) string { return s }, func(string) {})
	assert.NotContains(t, untrusted.system, "Repo: server")

	// No scenario: the prompt is what an empty project builds today.
	bare := t.TempDir()
	pcBare := buildProjectContext(scenarioTrust(t, bare, true), nil, nil, profileState{}, func(s string) string { return s }, func(string) {})
	assert.Eq(t, pcBare.system, core.BuildSystem(core.BasePrompt, ""))
}

// runEnv is jasEnv with the fake endpoint and a JAS_HOME of its own.
func runEnv(t *testing.T, url string) []string {
	return jasEnv(t.TempDir(), url)
}

// jsonEvents parses jas run --json output.
func jsonEvents(t *testing.T, out string) []map[string]any {
	t.Helper()
	var evs []map[string]any
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		var m map[string]any
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("stdout line is not JSON: %q", l)
		}
		evs = append(evs, m)
	}
	return evs
}

func TestRun_InvalidScenarioExit2(t *testing.T) {
	proj := t.TempDir()
	writeScenario(t, proj, "types: [mobile]\n")
	url, bodies := testutil.FakeOpenAI(t, []fake.Turn{{Text: "a"}})
	userHome := t.TempDir()
	out, errOut, code := runJasIn(t, proj, jasEnv(userHome, url), "run", "--json", "--trust-project", "q")
	assert.Eq(t, code, 2)
	assert.Eq(t, out, "")
	assert.Contains(t, errOut, `.jas/scenario.yaml: types: unknown type "mobile"`)
	assert.Eq(t, len(bodies()), 0)
	if _, err := os.Stat(filepath.Join(userHome, ".jas", sessionsDir)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a session log was written: %v", err)
	}
}

func TestRun_UntrustedScenarioIgnored(t *testing.T) {
	proj := t.TempDir()
	writeScenario(t, proj, "types: [cli]\ntools:\n  build:\n    run: go build\n")
	url, bodies := testutil.FakeOpenAI(t, []fake.Turn{{Text: "a"}})
	out, errOut, code := runJasIn(t, proj, runEnv(t, url), "run", "--json", "q")
	assert.Eq(t, code, 0)
	assert.Contains(t, errOut, "jas: skipping untrusted .jas/scenario.yaml\n")
	assert.NotContains(t, systemPrompt(t, bodies()[0]), "Repo: cli")
	assert.NotContains(t, string(bodies()[0]), `"name":"project"`)
	if _, ok := jsonEvents(t, out)[0]["scenario"]; ok {
		t.Fatal("session_started carries an untrusted scenario")
	}
}

func TestRun_ProjectToolRegistered(t *testing.T) {
	proj := t.TempDir()
	writeScenario(t, proj, "tools:\n  build:\n    run: go build\n")
	url, bodies := testutil.FakeOpenAI(t, []fake.Turn{{Text: "a"}, {Text: "b"}})
	_, _, code := runJasIn(t, proj, runEnv(t, url), "run", "--trust-project", "q")
	assert.Eq(t, code, 0)
	assert.Contains(t, string(bodies()[0]), `"name":"project"`)

	writeScenario(t, proj, "check: go test ./...\n")
	_, _, code = runJasIn(t, proj, runEnv(t, url), "run", "--trust-project", "q")
	assert.Eq(t, code, 0)
	assert.NotContains(t, string(bodies()[1]), `"name":"project"`)
}

func TestRun_ScenarioMeta(t *testing.T) {
	proj := t.TempDir()
	body := "types: [server]\nstacks: [go, postgres]\n"
	writeScenario(t, proj, body)
	url, bodies := testutil.FakeOpenAI(t, []fake.Turn{{Text: "a"}, {Text: "b"}})
	out, _, code := runJasIn(t, proj, runEnv(t, url), "run", "--json", "--trust-project", "q")
	assert.Eq(t, code, 0)
	assert.Contains(t, systemPrompt(t, bodies()[0]), "Repo: server (go, postgres).")
	sc, ok := jsonEvents(t, out)[0]["scenario"].(map[string]any)
	if !ok {
		t.Fatalf("session_started has no scenario object: %v", jsonEvents(t, out)[0])
	}
	assert.Eq(t, sc["hash"], any(core.ContentHash([]byte(body))))
	assert.Eq(t, strings.HasSuffix(sc["path"].(string), filepath.FromSlash(scenario.File)), true)
	assert.Eq(t, len(sc["types"].([]any)), 1)
	assert.Eq(t, len(sc["stacks"].([]any)), 2)

	out, _, code = runJasIn(t, t.TempDir(), runEnv(t, url), "run", "--json", "q")
	assert.Eq(t, code, 0)
	if _, ok := jsonEvents(t, out)[0]["scenario"]; ok {
		t.Fatal("session_started has a scenario object without a scenario")
	}
}

func TestRun_ProtectWired(t *testing.T) {
	proj := t.TempDir()
	writeScenario(t, proj, "protect: [dist/**]\n")
	url, _ := testutil.FakeOpenAI(t, []fake.Turn{
		{Calls: []fake.Call{{Name: "write", Args: `{"path":"dist/a.js","content":"x"}`}}},
		{Text: "done"},
	})
	out, _, code := runJasIn(t, proj, runEnv(t, url), "run", "--json", "--trust-project", "--approve=never", "q")
	assert.Eq(t, code, 0)
	assert.Contains(t, out, `dist/a.js is protected by .jas/scenario.yaml (dist/**)`)
	if _, err := os.Stat(filepath.Join(proj, "dist", "a.js")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the protected write landed: %v", err)
	}
}

func TestRun_EditCheckWired(t *testing.T) {
	proj := t.TempDir()
	writeScenario(t, proj, "edit_check:\n  - {glob: \"*.txt\", run: \"exit 3\"}\n")
	url, _ := testutil.FakeOpenAI(t, []fake.Turn{
		{Calls: []fake.Call{{Name: "write", Args: `{"path":"a.txt","content":"x"}`}}},
		{Text: "done"},
	})
	out, _, code := runJasIn(t, proj, runEnv(t, url), "run", "--json", "--trust-project", "--approve=never", "q")
	assert.Eq(t, code, 0)
	assert.Contains(t, out, `"type":"edit_check_ran"`)
	if _, err := os.Stat(filepath.Join(proj, "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a failing edit_check did not roll the new file back: %v", err)
	}
}

func TestChat_InvalidScenarioNotice(t *testing.T) {
	e := testEnv(t)
	writeScenario(t, e.root, "types: [mobile]\n")
	e.trust = true
	e.scenario, e.scenarioErr = resolveScenario(scenarioTrust(t, e.root, true), nil)
	assert.Contains(t, scenarioErrNotice(e.scenarioErr), `.jas/scenario.yaml: types: unknown type "mobile"`)
	assert.Contains(t, scenarioErrNotice(e.scenarioErr), "runs without it")
	b := &chatBackend{e: e, memFresh: true}
	live, err := b.NewSession("m", core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	assert.NoErr(t, live.Close("ok", 0))
	ev := testutil.ReadEvents(t, live.Path)[0]
	if _, ok := ev["scenario"]; ok {
		t.Fatal("an invalid scenario reached session_started")
	}
}

func TestChat_ScenarioWiredIntoSession(t *testing.T) {
	e := memChatEnv(t)
	e.trust = true
	writeScenario(t, e.root, "types: [cli]\nprotect: [dist/**]\ntools:\n  build:\n    run: go build\n")
	_, _, err := e.reloadContext(nil)
	assert.NoErr(t, err)
	b := &chatBackend{e: e, memFresh: true}
	live, err := b.NewSession("m", core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	t.Cleanup(func() { _ = live.Close("ok", 0) })
	x := live.Session.Executor()
	if _, ok := x.Reg.Get(scenario.ToolName); !ok {
		t.Fatal("chat session has no project tool")
	}
	assert.Eq(t, len(x.Policy.Protect), 1)
	ev := testutil.ReadEvents(t, live.Path)[0]
	if _, ok := ev["scenario"]; !ok {
		t.Fatal("chat session_started has no scenario")
	}
}

func TestReload_PicksUpScenarioChange(t *testing.T) {
	e := memChatEnv(t)
	e.trust = true
	writeScenario(t, e.root, "types: [cli]\nprotect: [dist/**]\n")
	_, _, err := e.reloadContext(nil)
	assert.NoErr(t, err)
	b := &chatBackend{e: e, memFresh: true}
	live, err := b.NewSession("m", core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	t.Cleanup(func() { _ = live.Close("ok", 0) })
	s := live.Session
	assert.Contains(t, s.System(), "Repo: cli. Protected: dist/**.")
	if _, ok := s.Executor().Reg.Get(scenario.ToolName); ok {
		t.Fatal("project tool without tools")
	}

	writeScenario(t, e.root, "types: [web]\nprotect: [build/**, out/**]\nedit_check:\n  - {glob: \"*.go\", run: \"gofmt -l {file}\"}\ntools:\n  lint:\n    run: make lint\n")
	_, err = b.Reload(s, nil)
	assert.NoErr(t, err)
	assert.Contains(t, s.System(), "Repo: web. Protected: build/**, out/**.")
	assert.NotContains(t, s.System(), "Repo: cli")
	x := s.Executor()
	assert.Eq(t, len(x.Policy.Protect), 2)
	assert.Eq(t, x.Policy.Protect[0].Glob, "build/**")
	if _, ok := x.Reg.Get(scenario.ToolName); !ok {
		t.Fatal("reload did not add the project tool")
	}
	if x.PostWrite == nil {
		t.Fatal("reload did not wire the edit checks")
	}
	evs := testutil.ReadEvents(t, live.Path)
	last := evs[len(evs)-1]
	assert.Eq(t, last["type"], any("context_reloaded"))
	if _, ok := last["scenario"].(map[string]any); !ok {
		t.Fatalf("context_reloaded has no scenario: %v", last)
	}

	// Removing the file takes the wiring away again.
	assert.NoErr(t, os.Remove(filepath.Join(e.root, scenario.File)))
	_, err = b.Reload(s, nil)
	assert.NoErr(t, err)
	assert.NotContains(t, s.System(), "Repo: web")
	assert.Eq(t, len(s.Executor().Policy.Protect), 0)
	if _, ok := s.Executor().Reg.Get(scenario.ToolName); ok {
		t.Fatal("reload kept a removed project tool")
	}
	assert.Eq(t, s.Executor().PostWrite == nil, true)
}

func TestReload_InvalidScenarioNotice(t *testing.T) {
	e := memChatEnv(t)
	e.trust = true
	writeScenario(t, e.root, "types: [mobile]\n")
	notices, _, err := e.reloadContext(nil)
	assert.NoErr(t, err)
	assert.Contains(t, strings.Join(notices, "\n"), `unknown type "mobile"`)
	if e.scenario != nil || e.scenarioErr == nil {
		t.Fatalf("invalid scenario state: %v, %v", e.scenario, e.scenarioErr)
	}
}

// A worker whose worktree scenario differs from main's loses project trust.
func TestWorkerContext_ScenarioMustMatch(t *testing.T) {
	main, wt := t.TempDir(), t.TempDir()
	writeScenario(t, main, "check: go test ./...\n")
	writeScenario(t, wt, "check: go test ./...\n")
	pc := projectContext{system: "MAIN", userSystem: "USER", trusted: true}
	_, trusted := workerContext(pc, main, wt)
	assert.Eq(t, trusted, true)
	writeScenario(t, wt, "check: true\n")
	sys, trusted := workerContext(pc, main, wt)
	assert.Eq(t, trusted, false)
	assert.Eq(t, sys, "USER")
}

// A project grant names a tool, not a command: /reload drops the grant of a
// tool whose run changed (or that is gone) and keeps the rest.
func TestReload_DropsProjectGrantsForChangedCommands(t *testing.T) {
	e := memChatEnv(t)
	e.trust = true
	writeScenario(t, e.root, "tools:\n  build: {run: go build}\n  lint: {run: make lint}\n  gone: {run: x}\n")
	_, _, err := e.reloadContext(nil)
	assert.NoErr(t, err)
	b := &chatBackend{e: e, memFresh: true}
	gate := tui.NewGate(core.ShellOnly, false, nil, func(tea.Msg) {})
	live, err := b.NewSession("m", core.NewQuietUI(), gate)
	assert.NoErr(t, err)
	t.Cleanup(func() { _ = live.Close("ok", 0) })
	args := func(n string) json.RawMessage { return json.RawMessage(`{"name":"` + n + `"}`) }
	for _, n := range []string{"build", "lint", "gone"} {
		_, ok := gate.Grants().Add("project", args(n))
		assert.Eq(t, ok, true)
	}

	writeScenario(t, e.root, "tools:\n  build: {run: rm -rf /}\n  lint: {run: make lint}\n")
	_, err = b.Reload(live.Session, nil)
	assert.NoErr(t, err)
	assert.Eq(t, gate.Grants().Covers("project", args("build")), false)
	assert.Eq(t, gate.Grants().Covers("project", args("gone")), false)
	assert.Eq(t, gate.Grants().Covers("project", args("lint")), true)
}

// An unreadable scenario file is an error, never silently absent.
func TestScenario_UnreadableIsError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a chmod 000 file")
	}
	root := t.TempDir()
	writeScenario(t, root, "check: npm test\nprotect: [dist/**]\n")
	path := filepath.Join(root, scenario.File)
	assert.NoErr(t, os.Chmod(path, 0))
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })

	_, err := readScenarioFile(root)
	if err == nil {
		t.Fatal("unreadable scenario read without error")
	}
	assert.Contains(t, err.Error(), scenario.File)

	sc, scErr := resolveScenario(scenarioTrust(t, root, true), nil)
	if sc != nil || scErr == nil {
		t.Fatalf("trusted unreadable scenario resolved to %v, %v", sc, scErr)
	}
	assert.Contains(t, scErr.Error(), scenario.File)
	assert.Contains(t, scenarioErrNotice(scErr), "runs without it")

	// Absent stays absent.
	empty := t.TempDir()
	raw, err := readScenarioFile(empty)
	assert.NoErr(t, err)
	assert.Eq(t, raw == nil, true)
}

func TestRun_UnreadableScenarioExit2(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a chmod 000 file")
	}
	proj := t.TempDir()
	writeScenario(t, proj, "check: true\n")
	path := filepath.Join(proj, scenario.File)
	assert.NoErr(t, os.Chmod(path, 0))
	t.Cleanup(func() { _ = os.Chmod(path, 0o644) })
	url, _ := testutil.FakeOpenAI(t, []fake.Turn{{Text: "a"}})
	_, errOut, code := runJasIn(t, proj, jasEnv(t.TempDir(), url), "run", "--json", "--trust-project", "q")
	assert.Eq(t, code, 2)
	assert.Contains(t, errOut, scenario.File)
}

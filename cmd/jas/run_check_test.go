package main

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/internal/testutil"
	"github.com/jasonli0226/jas-agent/providers/fake"
)

const checkScenario = "check: test -f ok\n"

// checkProject is a temp project with checkScenario, a git repo when git.
func checkProject(t *testing.T, git bool) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the check uses POSIX test")
	}
	proj := t.TempDir()
	writeScenario(t, proj, checkScenario)
	if git {
		cmd := exec.Command("git", "init", "-q")
		cmd.Dir = proj
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git init: %v: %s", err, out)
		}
	}
	return proj
}

// checkRuns are the check_ran events in out (jas run --json).
func checkRuns(t *testing.T, out string) []map[string]any {
	t.Helper()
	var runs []map[string]any
	for _, ev := range jsonEvents(t, out) {
		if ev["type"] == "check_ran" {
			runs = append(runs, ev)
		}
	}
	return runs
}

var (
	writeOK  = fake.Turn{Calls: []fake.Call{{Name: "write", Args: `{"path":"ok","content":"x"}`}}}
	writeX   = fake.Turn{Calls: []fake.Call{{Name: "write", Args: `{"path":"x","content":"x"}`}}}
	shellOK  = fake.Turn{Calls: []fake.Call{{Name: "shell", Args: `{"command":"touch ok"}`}}}
	readScen = fake.Turn{Calls: []fake.Call{{Name: "read", Args: `{"path":".jas/scenario.yaml"}`}}}
)

func runCheckJas(t *testing.T, proj string, turns []fake.Turn, extra ...string) (string, string, int, func() [][]byte) {
	t.Helper()
	url, bodies := testutil.FakeOpenAI(t, turns)
	args := append([]string{"run", "--json", "--trust-project", "--approve=never"}, extra...)
	out, errOut, code := runJasIn(t, proj, runEnv(t, url), append(args, "q")...)
	return out, errOut, code, bodies
}

func TestRunCheck_NoChangeSkips(t *testing.T) {
	proj := checkProject(t, true)
	out, _, code, _ := runCheckJas(t, proj, []fake.Turn{readScen, {Text: "done"}})
	assert.Eq(t, code, 0)
	assert.Eq(t, len(checkRuns(t, out)), 0)
}

func TestRunCheck_WriteTriggers(t *testing.T) {
	proj := checkProject(t, false)
	out, errOut, code, _ := runCheckJas(t, proj, []fake.Turn{writeOK, {Text: "done"}})
	assert.Eq(t, code, 0)
	assert.Eq(t, strings.Contains(errOut, "check failed"), false)
	runs := checkRuns(t, out)
	assert.Eq(t, len(runs), 1)
	assert.Eq(t, runs[0]["round"], any(1.0))
	assert.Eq(t, runs[0]["exit_code"], any(0.0))
	assert.Eq(t, runs[0]["cmd"], any("test -f ok"))
}

func TestRunCheck_ShellChangeTriggersInGit(t *testing.T) {
	proj := checkProject(t, true)
	out, _, code, _ := runCheckJas(t, proj, []fake.Turn{shellOK, {Text: "done"}})
	assert.Eq(t, code, 0)
	runs := checkRuns(t, out)
	assert.Eq(t, len(runs), 1)
	assert.Eq(t, runs[0]["exit_code"], any(0.0))
}

func TestRunCheck_ShellChangeOutsideGitIgnored(t *testing.T) {
	proj := checkProject(t, false)
	out, _, code, _ := runCheckJas(t, proj, []fake.Turn{shellOK, {Text: "done"}})
	assert.Eq(t, code, 0)
	assert.Eq(t, len(checkRuns(t, out)), 0)
}

func TestRunCheck_FixRound(t *testing.T) {
	proj := checkProject(t, true)
	writeScenario(t, proj, "check: echo CHECK-OUT-73; test -f ok\n")
	out, errOut, code, bodies := runCheckJas(t, proj, []fake.Turn{
		{Calls: []fake.Call{{Name: "shell", Args: `{"command":"touch x"}`}}}, {Text: "first"},
		writeOK, {Text: "second"},
	})
	assert.Eq(t, code, 0)
	runs := checkRuns(t, out)
	assert.Eq(t, len(runs), 2)
	assert.Eq(t, runs[0]["round"], any(1.0))
	assert.Eq(t, runs[0]["exit_code"], any(1.0))
	assert.Eq(t, runs[1]["round"], any(2.0))
	assert.Eq(t, runs[1]["exit_code"], any(0.0))
	assert.Eq(t, len(bodies()), 4)
	fix := string(bodies()[2])
	assert.Contains(t, fix, "check failed: echo CHECK-OUT-73; test -f ok (exit 1)")
	assert.Contains(t, fix, "CHECK-OUT-73\\n")
	assert.Contains(t, errOut, "jas: check failed: echo CHECK-OUT-73; test -f ok (exit 1); one fix round\n")
	evs := jsonEvents(t, out)
	end := evs[len(evs)-1]
	assert.Eq(t, end["type"], any("session_ended"))
	assert.Eq(t, end["exit_code"], any(0.0))
}

func TestRunCheck_FixRoundPrintsFinalAnswer(t *testing.T) {
	proj := checkProject(t, false)
	url, _ := testutil.FakeOpenAI(t, []fake.Turn{writeX, {Text: "FIRST-ANSWER"}, writeOK, {Text: "SECOND-ANSWER"}})
	out, errOut, code := runJasIn(t, proj, runEnv(t, url), "run", "--trust-project", "--approve=never", "q")
	assert.Eq(t, code, 0)
	assert.Contains(t, out, "SECOND-ANSWER")
	assert.Contains(t, errOut, "jas: check failed: test -f ok (exit 1); one fix round\n")
}

func TestRunCheck_Exit6(t *testing.T) {
	proj := checkProject(t, false)
	_, errOut, code, bodies := runCheckJas(t, proj, []fake.Turn{writeX, {Text: "first"}, {Text: "second"}})
	assert.Eq(t, code, 6)
	assert.Eq(t, len(bodies()), 3)
	assert.Contains(t, errOut, "check failed after the fix round: test -f ok")
}

func TestRunCheck_NoCheckFlag(t *testing.T) {
	proj := checkProject(t, false)
	out, _, code, _ := runCheckJas(t, proj, []fake.Turn{writeX, {Text: "done"}}, "--no-check")
	assert.Eq(t, code, 0)
	assert.Eq(t, len(checkRuns(t, out)), 0)
}

func TestRunCheck_JSON(t *testing.T) {
	proj := checkProject(t, false)
	out, _, code, _ := runCheckJas(t, proj, []fake.Turn{writeX, {Text: "first"}, {Text: "second"}})
	assert.Eq(t, code, 6)
	runs := checkRuns(t, out)
	assert.Eq(t, len(runs), 2)
	for i, r := range runs {
		assert.Eq(t, r["round"], any(float64(i+1)))
		assert.Eq(t, r["exit_code"], any(1.0))
	}
	evs := jsonEvents(t, out)
	end := evs[len(evs)-1]
	assert.Eq(t, end["type"], any("session_ended"))
	assert.Eq(t, end["exit_code"], any(6.0))
	assert.Eq(t, end["reason"], any("check failed after the fix round: test -f ok"))
}

func TestRunCheck_NoScenario(t *testing.T) {
	proj := t.TempDir()
	out, _, code, bodies := runCheckJas(t, proj, []fake.Turn{writeX, {Text: "done"}})
	assert.Eq(t, code, 0)
	assert.Eq(t, len(checkRuns(t, out)), 0)
	assert.Eq(t, len(bodies()), 2)
	assert.Eq(t, strings.Contains(out, `"round"`), false)
}

func TestRunCheck_NoCheckFlagNotASetting(t *testing.T) {
	ra, err := parseRun([]string{"--no-check", "q"})
	assert.NoErr(t, err)
	assert.Eq(t, ra.noCheck, true)
	if _, ok := ra.flags["no_check"]; ok {
		t.Fatal("--no-check recorded as a setting")
	}
}

func TestGitStatusSnapshot(t *testing.T) {
	if _, ok := gitStatusSnapshot(t.TempDir()); ok {
		t.Fatal("ok outside git")
	}
	proj := checkProject(t, true)
	before, ok := gitStatusSnapshot(proj)
	assert.Eq(t, ok, true)
	writeScenario(t, proj, "check: true\n")
	assert.NoErr(t, exec.Command("touch", proj+"/new").Run())
	after, ok := gitStatusSnapshot(proj)
	assert.Eq(t, ok, true)
	assert.Eq(t, before != after, true)
}

func TestCheckFailedNotice_Status(t *testing.T) {
	same := func(s string) string { return s }
	assert.Contains(t, checkFailedNotice("make test", core.CheckResult{ExitCode: 2}, same), "(exit 2)")
	assert.Contains(t, checkFailedNotice("make test", core.CheckResult{ExitCode: -1, TimedOut: true}, same), "(timed out)")
	assert.Contains(t, checkFailedNotice("make test", core.CheckResult{ExitCode: -1}, same), "(could not run)")
}

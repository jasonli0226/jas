package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/farm"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/internal/testutil"
	"github.com/jasonli0226/jas-agent/providers/fake"
)

func TestPrintFarmStatus_FinalLine(t *testing.T) {
	for _, c := range []struct {
		name string
		m    farm.Manifest
		want string
	}{
		{"running", farm.Manifest{TotalTokens: 42}, "final: none yet  total tokens 42\n"},
		{"choice before reason", farm.Manifest{FinalChoice: "keep", TotalTokens: 42}, "final: none yet  total tokens 42\n"},
		{"ended", farm.Manifest{FinalChoice: "keep", Reason: "ok", TotalTokens: 7}, "final: keep (ok) exit 0  total tokens 7\n"},
		{"ended without choice", farm.Manifest{Reason: "interrupted", ExitCode: 130}, "final: - (interrupted) exit 130  total tokens 0\n"},
	} {
		t.Run(c.name, func(t *testing.T) {
			var b bytes.Buffer
			printFarmStatus(&b, c.m)
			if !strings.HasSuffix(b.String(), c.want) {
				t.Fatalf("got %q, want suffix %q", b.String(), c.want)
			}
		})
	}
}

// varLine is the jas farm vars line for name.
func varLine(t *testing.T, out, name string) string {
	t.Helper()
	for _, l := range strings.Split(out, "\n") {
		if f := strings.Fields(l); len(f) > 0 && f[0] == name {
			return l
		}
	}
	t.Fatalf("no %s line in:\n%s", name, out)
	return ""
}

func TestFarmVars_ScenarioProvenance(t *testing.T) {
	repo, home := farmRepo(t), farmHome(t, "")
	writeScenario(t, repo, "check: make s\ntools:\n  lint:\n    run: make lint\n")
	assert.NoErr(t, os.WriteFile(filepath.Join(repo, ".jas", "farm.yaml"), []byte("vars:\n  lint: golint\n"), 0o644))
	out, errOut, code := runJasIn(t, repo, farmEnv("http://127.0.0.1:1", home), "farm", "vars", "--trust-project")
	assert.Eq(t, code, 0)
	check := varLine(t, out, "check")
	assert.Contains(t, check, "make s")
	if !strings.HasSuffix(strings.TrimSpace(check), "(scenario)") {
		t.Fatalf("check line %q lacks (scenario)", check)
	}
	lint := varLine(t, out, "lint")
	assert.Contains(t, lint, "golint")
	if !strings.HasSuffix(strings.TrimSpace(lint), "(project, overrides scenario)") {
		t.Fatalf("lint line %q lacks (project, overrides scenario)", lint)
	}
	assert.Eq(t, strings.Count(errOut, "jas: .jas/farm.yaml vars.lint overrides .jas/scenario.yaml tools.lint; move it to the scenario\n"), 1)
}

func TestFarmVars_InvalidScenarioExit2(t *testing.T) {
	repo, home := farmRepo(t), farmHome(t, "true")
	writeScenario(t, repo, "types: [mobile]\n")
	_, errOut, code := runJasIn(t, repo, farmEnv("http://127.0.0.1:1", home), "farm", "vars", "--trust-project")
	assert.Eq(t, code, 2)
	assert.Contains(t, errOut, `.jas/scenario.yaml: types: unknown type "mobile"`)
}

func TestFarmRun_InvalidScenarioExit2(t *testing.T) {
	repo, home := farmRepo(t), farmHome(t, "true")
	plan := approvedPlan(t, repo)
	writeScenario(t, repo, "types: [mobile]\n")
	url, reqs := testutil.FakeOpenAI(t, nil)
	_, errOut, code := runJasIn(t, repo, farmRunEnv(url, home, t), "farm", "run", plan, "--trust-project", "--allow-dirty")
	assert.Eq(t, code, 2)
	assert.Contains(t, errOut, `.jas/scenario.yaml: types: unknown type "mobile"`)
	_, errOut, code = runJasIn(t, repo, farmEnv(url, home), "farm", "plan", "add a flag", "--trust-project", "--allow-dirty")
	assert.Eq(t, code, 2)
	assert.Contains(t, errOut, `.jas/scenario.yaml: types: unknown type "mobile"`)
	assert.Eq(t, len(reqs()), 0)
	assert.Eq(t, len(farmDirs(t, home)), 0)
}

// A committed scenario gives the farm its check and every worker the
// project tool.
func TestFarmRun_ScenarioCheckAndTool(t *testing.T) {
	repo, home := farmRepo(t), farmHome(t, "")
	writeScenario(t, repo, "check: \"true\"\ntools:\n  build:\n    run: \"true\"\n")
	gitIn(t, repo, "add", ".")
	gitIn(t, repo, "commit", "-q", "-m", "scenario")
	plan := approvedPlan(t, repo)
	url, reqs := testutil.FakeOpenAI(t, []fake.Turn{{Text: "a done"}, {Text: "b done"}})
	out, errOut, code := runJasIn(t, repo, farmRunEnv(url, home, t), "farm", "run", plan, "--json", "--trust-project")
	if code != 0 {
		t.Fatalf("exit %d; stderr %s; stdout %s", code, errOut, out)
	}
	bodies := reqs()
	assert.Eq(t, len(bodies), 2)
	for _, b := range bodies {
		assert.Contains(t, string(b), `"name":"project"`)
	}
}

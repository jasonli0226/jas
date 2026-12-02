package main

import (
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/skills"
)

// jasRunSkill reads the embedded jas-run skill: the invocation contract for
// other agents that delegate a bounded job to `jas run` (#288).
func jasRunSkill(t *testing.T) string {
	t.Helper()
	sub, err := fs.Sub(manualSkills, "manual")
	if err != nil {
		t.Fatal(err)
	}
	// embed.FS is slash-only; filepath.Join would yield a backslash on Windows.
	data, err := fs.ReadFile(sub, path.Join("jas-run", "SKILL.md"))
	if err != nil {
		t.Fatalf("read embedded jas-run skill: %v", err)
	}
	return string(data)
}

// The skill must load and validate: parseable frontmatter, a name that
// routes, and a body. Read through the real loader (installManualSkills
// then Discover, the same path every startup takes).
func TestJasRunSkill_Valid(t *testing.T) {
	root := t.TempDir()
	if err := installManualSkills(root); err != nil {
		t.Fatalf("install embedded skills: %v", err)
	}
	got, warns := skills.Discover(skills.BuiltinSources(root), func(string) bool { return false })
	if len(warns) > 0 {
		t.Fatalf("warnings: %s", strings.Join(warns, "; "))
	}
	for _, s := range got {
		if s.Name == "jas-run" {
			assert.Contains(t, s.Description, "jas run")
			return
		}
	}
	t.Fatal("jas-run skill not discovered among the installed skills")
}

// The skill teaches only the shipped surface: v2 scenarios, jas spec,
// jas bootstrap, the farm and jas attach must not appear as available.
func TestJasRunSkill_NoUnshipped(t *testing.T) {
	body := jasRunSkill(t)
	for _, banned := range []string{"scenario.yaml", "jas spec", "jas bootstrap", "jas attach", "farm"} {
		if strings.Contains(body, banned) {
			t.Errorf("jas-run skill mentions unbuilt or removed feature %q", banned)
		}
	}
}

// The exit codes and the event-log path the skill teaches must match the
// binary's constants, so a parent agent reads correct codes.
func TestJasRunSkill_ExitCodesAndLog(t *testing.T) {
	body := jasRunSkill(t)
	assert.Contains(t, body, "events.jsonl")
	assert.Contains(t, body, "~/.jas/sessions/<id>/events.jsonl")
	for _, code := range []string{"| 0 |", "| 1 |", "| 2 |", "| 3 |", "| 4 |", "| 5 |", "| 6 |", "| 7 |", "| 8 |", "| 9 |", "| 130 |"} {
		assert.Contains(t, body, code)
	}
	assert.Contains(t, body, "retired")
}

// Every `jas run` flag the binary registers must appear in the skill, so
// the taught contract cannot drift behind the FlagSet.
func TestJasRunSkill_Flags(t *testing.T) {
	body := jasRunSkill(t)
	flagRE := regexp.MustCompile(`fs\.(?:Bool|String|Int)(?:Var)?\((?:&[\w.]+, )?"([\w-]+)"`)
	src := readFile(t, "run.go")
	var flags []string
	for _, m := range flagRE.FindAllStringSubmatch(src, -1) {
		flags = append(flags, m[1])
	}
	if len(flags) < 5 { // the regexp stopped matching run.go's flags
		t.Fatalf("found only %d flags in run.go; update the pattern", len(flags))
	}
	for _, f := range flags {
		assert.Contains(t, body, "--"+f)
	}
}

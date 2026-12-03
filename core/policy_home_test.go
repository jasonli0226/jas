package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
)

// homePolicy is a policy with only JasHome set: no ProfileSkills, no
// ProfileMemory, no read roots, so anything the home lift does shows.
func homePolicy(t *testing.T, f profileFixture) ExecPolicy {
	return ExecPolicy{Root: realpath(t, t.TempDir()), JasHome: f.jas}
}

// TestResolve_ProfileHomeFiles covers criteria 1-3: AGENTS.md, profile.yaml,
// config.json, skills and memory of a missing, existing and inactive profile
// resolve for a write when JasHome names the jas home.
func TestResolve_ProfileHomeFiles(t *testing.T) {
	f := homeProfileFixture(t)
	p := homePolicy(t, f)
	for path, want := range map[string]string{
		"~/.jas/profiles/ds/AGENTS.md":                      filepath.Join(f.jas, "profiles", "ds", "AGENTS.md"),
		"~/.jas/profiles/ds/config.json":                    filepath.Join(f.jas, "profiles", "ds", "config.json"),
		"~/.jas/profiles/ds/profile.yaml":                   filepath.Join(f.jas, "profiles", "ds", "profile.yaml"),
		"~/.jas/profiles/ds/skills/demo/SKILL.md":           filepath.Join(f.demo, "SKILL.md"),
		"~/.jas/profiles/fresh/AGENTS.md":                   filepath.Join(f.jas, "profiles", "fresh", "AGENTS.md"), // missing profile
		"~/.jas/profiles/fresh/skills/a/SKILL.md":           filepath.Join(f.jas, "profiles", "fresh", "skills", "a", "SKILL.md"),
		"~/.jas/profiles/other/AGENTS.md":                   filepath.Join(f.jas, "profiles", "other", "AGENTS.md"), // inactive
		"~/.jas/profiles/other/config.json":                 filepath.Join(f.jas, "profiles", "other", "config.json"),
		"~/.jas/profiles/other/skills/x/SKILL.md":           filepath.Join(f.otherSkill, "SKILL.md"),
		"~/.jas/profiles/other/memory/note.md":              filepath.Join(f.jas, "profiles", "other", "memory", "note.md"),
		filepath.Join(f.jas, "profiles", "ds", "AGENTS.md"): filepath.Join(f.jas, "profiles", "ds", "AGENTS.md"), // absolute spelling
	} {
		got, err := p.Resolve(path)
		assert.NoErr(t, err)
		assert.Eq(t, got, want)
		if !p.InProfileHome(got) {
			t.Fatalf("InProfileHome(%q) = false", got)
		}
	}
	if p.InProfileHome(filepath.Join(p.Root, "x.go")) {
		t.Fatal("InProfileHome held for a project file")
	}
	// a write tool would MkdirAll the profile dir; the lift itself must not
	// need the directory to exist (fresh case above) nor lift a dangling link
}

// TestResolve_ProfileHomeSymlink covers criterion 4: a profile directory that
// is a symlink at the jas home, its parent or an outside folder lifts
// nothing, so auth.json through it stays unwritable.
func TestResolve_ProfileHomeSymlink(t *testing.T) {
	f := homeProfileFixture(t)
	p := homePolicy(t, f)
	outside := filepath.Join(realpath(t, t.TempDir()), "profiles", "mimic", "AGENTS.md")
	writeFile(t, outside, "x")
	assert.NoErr(t, os.MkdirAll(filepath.Join(f.jas, "profiles"), 0o755))
	assert.NoErr(t, os.MkdirAll(filepath.Dir(outside), 0o755))
	assert.NoErr(t, os.Symlink(f.jas, filepath.Join(f.jas, "profiles", "linked")))
	assert.NoErr(t, os.Symlink(f.home, filepath.Join(f.jas, "profiles", "linked-home")))
	assert.NoErr(t, os.Symlink(filepath.Dir(outside), filepath.Join(f.jas, "profiles", "linked-away")))
	for _, path := range []string{
		"~/.jas/profiles/linked/auth.json",
		"~/.jas/profiles/linked/AGENTS.md",
		"~/.jas/profiles/linked-home/.jas/auth.json",
		"~/.jas/profiles/linked-away/mimic/AGENTS.md",
	} {
		if _, err := p.Resolve(path); err == nil {
			t.Fatalf("Resolve(%q): a profile link allowed a write", path)
		}
	}
	// a path that climbs inside a real profile still resolves inside it
	got, err := p.Resolve("~/.jas/profiles/ds/skills/demo/../../AGENTS.md")
	assert.NoErr(t, err)
	assert.Eq(t, got, filepath.Join(f.jas, "profiles", "ds", "AGENTS.md"))
}

// TestResolve_ProfileHomeDenied covers criteria 5 and 9: with JasHome set the
// floor files stay refused, and floor patterns apply inside a profile dir.
func TestResolve_ProfileHomeDenied(t *testing.T) {
	f := homeProfileFixture(t)
	p := homePolicy(t, f)
	for _, path := range []string{
		"~/.jas/auth.json",
		"~/.jas/trust.json",
		"~/.jas/config.json",
		"~/.jas/sessions/one.json",
		"~/.jas/manual/jas/SKILL.md",
		"~/.jas/profiles/ds/skills/demo/.env",
		"~/.jas/profiles/ds/skills/fresh/.env",
		"~/.jas/profiles/ds/skills/fresh/secrets/key",
		"~/.jas/profiles/ds/secrets/key",
		"~/.jas/profiles/fresh/skills/id_rsa",
	} {
		if _, err := p.Resolve(path); err == nil {
			t.Fatalf("Resolve(%q): expected refusal", path)
		}
	}
	if _, err := p.Resolve("~/.jas/profiles/ds/skills/demo/.env"); err != nil {
		assert.Contains(t, err.Error(), "path denied by policy")
	}
}

// TestResolve_NoJasHome covers criterion 6's JasHome-empty half: without
// JasHome everything under the jas home stays refused.
func TestResolve_NoJasHome(t *testing.T) {
	f := homeProfileFixture(t)
	p := homePolicy(t, f)
	p.JasHome = ""
	for _, path := range []string{
		"~/.jas/profiles/ds/AGENTS.md",
		"~/.jas/profiles/fresh/AGENTS.md",
		"~/.jas/profiles/other/skills/x/SKILL.md",
	} {
		if _, err := p.Resolve(path); err == nil {
			t.Fatalf("Resolve(%q): no JasHome, expected refusal", path)
		}
	}
}

// TestResolve_ProfileHomeReadsAndShellUnchanged covers criterion 6: with
// JasHome set, reads of other profiles' files and the shell token filter
// behave exactly as before the home lift existed.
func TestResolve_ProfileHomeReadsAndShellUnchanged(t *testing.T) {
	f := homeProfileFixture(t)
	p := homePolicy(t, f)
	for _, path := range []string{
		"~/.jas/profiles/ds/AGENTS.md",
		"~/.jas/profiles/ds/config.json",
		"~/.jas/profiles/other/skills/x/SKILL.md",
		"~/.jas/profiles/ds/skills/demo/SKILL.md",
	} {
		if _, err := p.ResolveRead(path); err == nil {
			t.Fatalf("ResolveRead(%q): the home lift widened reads", path)
		}
	}
	for _, tok := range []string{
		"~/.jas/profiles/ds/AGENTS.md",
		"~/.jas/auth.json",
		filepath.Join(f.jas, "profiles", "other", "skills", "x", "SKILL.md"),
	} {
		if !p.DeniedToken(tok) {
			t.Fatalf("DeniedToken(%q): the home lift widened the shell filter", tok)
		}
	}
	// ProfileScope still roots at the skills lift, never at a profile dir
	ps := p.ProfileScope()
	if ps.Root == f.jas || filepath.Dir(ps.Root) == filepath.Join(f.jas, "profiles") {
		t.Fatalf("ProfileScope rooted at %q", ps.Root)
	}
	if !ps.Denied(filepath.Join(f.jas, "profiles", "ds", "config.json")) {
		t.Fatal("ProfileScope allowed the profile config")
	}
}

// TestResolve_ProfileHomeWithSkillsLift covers a real session's shape:
// ProfileSkills and JasHome both set. The skills lift serves the active
// profile's skills, the home lift every profile directory, and neither
// widens the other's floor.
func TestResolve_ProfileHomeWithSkillsLift(t *testing.T) {
	f := homeProfileFixture(t)
	p := ExecPolicy{Root: realpath(t, t.TempDir()), ProfileSkills: f.skills, JasHome: f.jas}
	got, err := p.Resolve("~/.jas/profiles/other/AGENTS.md")
	assert.NoErr(t, err)
	assert.Eq(t, got, filepath.Join(f.jas, "profiles", "other", "AGENTS.md"))
	if !p.InProfileHome(got) {
		t.Fatal("InProfileHome = false for an inactive profile's AGENTS.md")
	}
	got, err = p.Resolve("~/.jas/profiles/ds/skills/demo/SKILL.md")
	assert.NoErr(t, err)
	assert.Eq(t, got, filepath.Join(f.demo, "SKILL.md"))
	// the skills-lift scope still denies what it always did
	if !p.Denied(filepath.Join(f.jas, "auth.json")) {
		t.Fatal("base policy denied nothing")
	}
	for _, path := range []string{
		"~/.jas/auth.json",
		"~/.jas/profiles/ds/skills/demo/.env",
	} {
		if _, err := p.Resolve(path); err == nil {
			t.Fatalf("Resolve(%q): expected refusal", path)
		}
	}
}

// TestExec_ProfileHomeMustAsk covers criteria 1 and 6b: a write into an
// inactive profile is always put to the user, and at level never it is
// refused, never auto-granted.
func TestExec_ProfileHomeMustAsk(t *testing.T) {
	f := homeProfileFixture(t)
	policy := ExecPolicy{Root: realpath(t, t.TempDir()), JasHome: f.jas}
	for path, want := range map[string]bool{
		"~/.jas/profiles/other/AGENTS.md": true,
		"~/.jas/profiles/fresh/AGENTS.md": true,
		"notes.md":                        false,
	} {
		for _, name := range []string{"write", "edit"} {
			var asked bool
			gate := gateFunc(func(tl Tool) (Decision, error) {
				asked = MustAsk(tl)
				assert.Eq(t, tl.Name(), name)
				return Granted, nil
			})
			e := newExec(&fakeLog{}, gate, &fakeTool{name: name, kind: Mutating})
			e.Policy = policy
			in, _ := json.Marshal(map[string]string{"path": path})
			c := call("1", name)
			c.Input = in
			_, err := e.Run(context.Background(), []providers.ContentBlock{c})
			assert.NoErr(t, err)
			if asked != want {
				t.Errorf("%s %s: MustAsk = %v, want %v", name, path, asked, want)
			}
		}
	}
	// level never: refused, not run
	w := &fakeTool{name: "write", kind: Mutating}
	a := &Approver{Level: Never}
	e := newExec(&fakeLog{}, a, w)
	e.Policy = policy
	in, _ := json.Marshal(map[string]string{"path": "~/.jas/profiles/other/AGENTS.md"})
	c := call("1", "write")
	c.Input = in
	_, rerr := e.Run(context.Background(), []providers.ContentBlock{c})
	var ee *ExitError
	if !errors.As(rerr, &ee) || ee.Code != ExitApprovalNeeded {
		t.Fatalf("never-level profile write: got %v, want exit %d", rerr, ExitApprovalNeeded)
	}
	w.mu.Lock()
	ran := w.calls > 0
	w.mu.Unlock()
	if ran {
		t.Fatal("a never-level gate ran a profile write")
	}
}

package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// This file holds the profile lift machinery: the read and write exceptions
// for the active profile's skills, inherited skills and memory directories,
// and the home write lifts under the jas home. See the ExecPolicy fields
// ProfileSkills, InheritedSkills, ProfileMemory and JasHome in tools.go.

// profileWrite resolves path for a write in the active profile's skills (own
// or inherited) or memory directory, or in any profile directory under the
// jas home (see JasHome). ok reports that path resolves inside one; the deny
// floor then applies there without JasHomeFloor and HomeDeny, rooted at that
// directory (and at the project too when the project holds it), so a skill's
// or note's .env or a link out to auth.json stays refused. With home=false
// the home lifts are left out: the read path resolves only a skills or
// memory lift, so reads of a profile's AGENTS.md, config.json or of an
// inactive profile stay denied.
func (p ExecPolicy) profileWrite(path string, home bool) (_ string, ok bool, _ error) {
	ls := p.lifts()
	if home {
		ls = append(ls, p.homeLifts()...)
	}
	if len(ls) == 0 {
		return "", false, nil
	}
	abs := path
	if !filepath.IsAbs(abs) {
		root, err := filepath.EvalSymlinks(p.Root)
		if err != nil {
			return "", false, nil
		}
		abs = filepath.Join(root, abs)
	}
	resolved, err := evalExisting(filepath.Clean(abs))
	if err != nil {
		return "", false, nil
	}
	for _, l := range ls {
		if within(l.resolved, resolved) {
			return p.liftedWrite(l, path, resolved)
		}
	}
	return "", false, nil
}

// liftedWrite applies the deny floor to a write resolved inside l.
func (p ExecPolicy) liftedWrite(l lift, path, resolved string) (_ string, ok bool, _ error) {
	scope := p
	scope.Root, scope.ReadRoots, scope.liftHome, scope.projectRoot = l.resolved, nil, true, ""
	scope.homeLift = []lift{l} // denyMatch lifts l (and only l) inside this scope
	if project, err := filepath.EvalSymlinks(p.Root); err == nil && within(project, l.resolved) {
		scope.projectRoot = project
	}
	if err := scope.checkDeny(path, resolved); err != nil {
		return "", true, err
	}
	return resolved, true, nil
}

// InProfileSkills reports whether the resolved path lies in the active
// profile's skills directory or an inherited one (InheritedSkills), where
// writes are always put to the user.
func (p ExecPolicy) InProfileSkills(resolved string) bool {
	for _, l := range p.skillsLifts() {
		if within(l.resolved, resolved) {
			return true
		}
	}
	return false
}

// skillFile names a skill's entry file, as skills discovery looks for it.
const skillFile = "SKILL.md"

// SkillFolder returns the resolved path of the skill folder (a first-level
// directory under the active profile's own skills directory) that holds the
// resolved path, or "" when the path is not inside such a folder: outside
// the own skills, the skills directory itself, a file directly in it, or the
// read exception is off. Inherited skills have no folder here.
//
// Discovery searches below a directory with no SKILL.md, so a first-level
// directory counts as a folder only when it is a skill: it holds SKILL.md,
// or this call writes it. A SKILL.md deeper down never has a folder. Either
// way a grant on the folder cannot cover a new nested skill.
func (p ExecPolicy) SkillFolder(resolved string) string {
	l, _ := p.skillsLift()
	if l.resolved == "" || !within(l.resolved, resolved) {
		return ""
	}
	rel, err := filepath.Rel(l.resolved, resolved)
	if err != nil || rel == "." {
		return ""
	}
	first, rest, ok := strings.Cut(rel, string(filepath.Separator))
	if !ok || rest == "" {
		return ""
	}
	dir := filepath.Join(l.resolved, first)
	isEntry := strings.EqualFold(filepath.Base(rest), skillFile)
	if isEntry && rest != filepath.Base(rest) {
		return "" // a nested SKILL.md would be another skill
	}
	if !isEntry {
		if _, err := os.Stat(filepath.Join(dir, skillFile)); err != nil {
			return ""
		}
	}
	return dir
}

// SharedSkillsOwner names the ancestor profile whose skills directory (an
// InheritedSkills lift) holds the resolved path, so a write there can say
// that every profile extending it shares the change; "" when no inherited
// lift holds it (the own skills, or anywhere else).
//
// The name is read from the lift's path, which must be the canonical
// <home>/profiles/<name>/skills (cmd/jas builds InheritedSkills in one place);
// carry the name alongside the dir if InheritedSkills ever gets another writer.
func (p ExecPolicy) SharedSkillsOwner(resolved string) string {
	ls, _ := p.inheritedLifts()
	for _, l := range ls {
		if within(l.resolved, resolved) {
			return filepath.Base(filepath.Dir(l.lexical))
		}
	}
	return ""
}

// InProfileMemory reports whether the resolved path lies in the active
// profile's memory directory, where writes are always put to the user.
func (p ExecPolicy) InProfileMemory(resolved string) bool {
	l, _ := p.memoryLift()
	return l.resolved != "" && within(l.resolved, resolved)
}

// InProfileHome reports whether the resolved path lies inside any profile
// directory under the jas home (JasHome), where writes are always put to
// the user; the skills and memory lifts of the active profile are checked first.
func (p ExecPolicy) InProfileHome(resolved string) bool {
	return p.InProfileSkills(resolved) || p.InProfileMemory(resolved) ||
		(p.JasHome != "" && holdsAny(p.homeLifts(), resolved))
}

// ProfileScope is the read scope rooted at ProfileSkills, or at the first
// InheritedSkills directory that is lifted when ProfileSkills is not, as
// readRoot returns it for a read root there; skill discovery uses its
// Denied. With no skills lift at all it is p without the lift. Like any
// lifted scope it lifts every profile lift, own and inherited skills and
// the profile memory (see denyMatch), and nothing else.
func (p ExecPolicy) ProfileScope() ExecPolicy {
	scope := p
	scope.liftHome, scope.projectRoot = false, ""
	if ls := p.skillsLifts(); len(ls) > 0 {
		scope.Root, scope.ReadRoots, scope.liftHome = ls[0].resolved, nil, true
	}
	return scope
}

// profileSkillsDir is the resolved ProfileSkills directory, or "" when the
// read exception is off; see profileLift.
func (p ExecPolicy) profileSkillsDir() string {
	l, _ := p.skillsLift()
	return l.resolved
}

// ProfileSkillsIgnored explains why an existing ProfileSkills directory gets
// no read exception (its skills are then not loaded), or returns "" when it
// is lifted, missing or unset. It covers the own directory only; see
// InheritedSkillsIgnored.
func (p ExecPolicy) ProfileSkillsIgnored() string {
	_, why := p.skillsLift()
	return why
}

// InheritedSkillsIgnored gives one reason, worded as ProfileSkillsIgnored,
// for each existing InheritedSkills directory that gets no read exception
// (its skills are then not loaded), in InheritedSkills order; nil when all
// are lifted, missing or unset.
func (p ExecPolicy) InheritedSkillsIgnored() []string {
	_, why := p.inheritedLifts()
	return why
}

// ProfileMemoryIgnored explains why an existing ProfileMemory directory gets
// no exception (memory is then unreadable and unwritable), or returns ""
// when it is lifted, missing or unset.
func (p ExecPolicy) ProfileMemoryIgnored() string {
	_, why := p.memoryLift()
	return why
}

// ProfileMemoryLifted reports whether the ProfileMemory directory gets the
// read and write exception. It can be false with ProfileMemoryIgnored "":
// memory/ is not a folder, or is missing behind a link.
func (p ExecPolicy) ProfileMemoryLifted() bool {
	l, _ := p.memoryLift()
	return l.resolved != ""
}

// Profile lift leaves: the directories under <home>/profiles/<name> that
// get the read and write exception.
const (
	skillsLeaf = "skills"
	memoryLeaf = "memory"
)

// lift is a profile read exception: the active profile's skills or memory
// directory, or an inherited (ancestor's) skills directory, as spelled
// (<home>/profiles/<name>/<leaf>) and as it resolves through symlinks. A
// path inside either is read without the jas home floor. Throughout this
// file "the active profile's skills" includes the inherited ones.
type lift struct{ lexical, resolved string }

func (l lift) holds(abs string) bool {
	return l.resolved != "" && (within(l.resolved, abs) || within(l.lexical, abs))
}

// holdsAny reports whether one of ls holds abs.
func holdsAny(ls []lift, abs string) bool {
	for _, l := range ls {
		if l.holds(abs) {
			return true
		}
	}
	return false
}

// skillsLift is the ProfileSkills lift; see profileLift.
func (p ExecPolicy) skillsLift() (lift, string) {
	return p.profileLift(skillsLeaf)
}

// memoryLift is the ProfileMemory lift; see profileLift.
func (p ExecPolicy) memoryLift() (lift, string) {
	return p.profileLift(memoryLeaf)
}

// inheritedLifts resolves each InheritedSkills directory with liftDir alone,
// exactly as the own skills: the lifts that are on, in order, and one
// reason per refused directory.
func (p ExecPolicy) inheritedLifts() (ls []lift, why []string) {
	for _, dir := range p.InheritedSkills {
		l, w := liftDir(dir, skillsLeaf)
		if l.resolved != "" {
			ls = append(ls, l)
		}
		if w != "" {
			why = append(why, w)
		}
	}
	return ls, why
}

// skillsLifts returns the skills lifts that are on: the own (ProfileSkills),
// then the inherited ones in InheritedSkills order.
func (p ExecPolicy) skillsLifts() []lift {
	var out []lift
	if l, _ := p.skillsLift(); l.resolved != "" {
		out = append(out, l)
	}
	inherited, _ := p.inheritedLifts()
	return append(out, inherited...)
}

// lifts returns the profile lifts that are on: own skills, inherited
// skills, then memory.
func (p ExecPolicy) lifts() []lift {
	out := p.skillsLifts()
	if l, _ := p.memoryLift(); l.resolved != "" {
		out = append(out, l)
	}
	return out
}

// spelled returns the ProfileSkills or ProfileMemory field for leaf.
func (p ExecPolicy) spelled(leaf string) string {
	if leaf == skillsLeaf {
		return p.ProfileSkills
	}
	return p.ProfileMemory
}

// profileLift resolves the lift for leaf (skills: ProfileSkills, memory:
// ProfileMemory). The skills lift is liftDir alone. The memory lift is also
// refused when it resolves to, inside or above any skills lift, own or
// inherited, so memory cannot alias skills (a memory link onto a skills
// tree, or both linked into one folder); no skills lift is ever affected
// by memory.
func (p ExecPolicy) profileLift(leaf string) (_ lift, why string) {
	l, why := liftDir(p.spelled(leaf), leaf)
	if leaf != memoryLeaf || l.resolved == "" {
		return l, why
	}
	for _, s := range p.skillsLifts() {
		if within(s.resolved, l.resolved) || within(l.resolved, s.resolved) {
			return lift{}, fmt.Sprintf("profile memory %s ignored: it resolves to %s, which is or overlaps the profile skills at %s; point it at a separate folder", l.lexical, l.resolved, s.resolved)
		}
	}
	return l, ""
}

// liftDir resolves one profile directory spelled as dir. The exception is
// on when the directory exists (or is missing with no link on its way, so a
// write can create it), is spelled <home>/profiles/<name>/<leaf>, and
// resolves either to <home>/profiles/<name>/<leaf> under the resolved jas
// home (so a symlinked $HOME, jas home or profile directory still works) or
// to a place that neither holds nor sits inside the jas home or ~/.jas (a
// link to a dotfiles folder). A link to the jas home, its profiles
// directory or another profile's directory would widen the lift over
// auth.json or other profiles, so it is refused and why names the reason.
func liftDir(dir, leaf string) (_ lift, why string) {
	if dir == "" {
		return lift{}, ""
	}
	clean := filepath.Clean(dir)
	profileDir := filepath.Dir(clean)
	name, profiles := filepath.Base(profileDir), filepath.Dir(profileDir)
	if !filepath.IsAbs(clean) || filepath.Base(clean) != leaf || filepath.Base(profiles) != "profiles" {
		return lift{}, ""
	}
	jasHome, err := filepath.EvalSymlinks(filepath.Dir(profiles))
	if err != nil {
		return lift{}, ""
	}
	want := filepath.Join(jasHome, "profiles", name, leaf)
	r, err := filepath.EvalSymlinks(clean)
	if os.IsNotExist(err) {
		// No <leaf>/ yet (the first personal skill or note creates it):
		// lift only when nothing on the way there is a link elsewhere.
		if r, err := evalExisting(clean); err == nil && r == want {
			return lift{lexical: clean, resolved: r}, ""
		}
		return lift{}, ""
	}
	if err != nil {
		return lift{}, ""
	}
	if fi, err := os.Stat(r); err != nil || !fi.IsDir() {
		return lift{}, ""
	}
	if r == want {
		return lift{lexical: clean, resolved: r}, ""
	}
	guarded := []string{jasHome}
	if h := homeDir(); h != "" {
		floor := filepath.Join(h, ".jas")
		if fr, err := filepath.EvalSymlinks(floor); err == nil {
			floor = fr
		}
		guarded = append(guarded, floor)
	}
	for _, g := range guarded {
		if within(g, r) || within(r, g) {
			return lift{}, fmt.Sprintf("profile %s %s ignored: it resolves to %s, which is or overlaps the jas home (auth, config, other profiles); point it at a folder outside %s", leaf, clean, r, g)
		}
	}
	return lift{lexical: clean, resolved: r}, ""
}

// homeLifts returns the home write lifts: one per profile directory that
// exists under JasHome/profiles (or is missing with no link on its way, so a
// write can create it). Unlike liftDir — which lets a skills/ link resolve
// outside the jas home — a home lift exists only when the directory resolves
// strictly under the resolved JasHome/profiles: a profile directory linked
// at, inside or above the jas home, or anywhere else, lifts nothing, so no
// lift can widen onto auth.json or beyond profiles. Home lifts are never
// part of lifts(): only profileWrite, liftedWrite and InProfileHome consult
// them, so reads, walks and the shell filter keep the full floor.
func (p ExecPolicy) homeLifts() []lift {
	if p.JasHome == "" {
		return nil
	}
	jasHome, err := filepath.EvalSymlinks(p.JasHome)
	if err != nil {
		return nil
	}
	profiles := filepath.Join(jasHome, "profiles")
	if r, err := filepath.EvalSymlinks(profiles); err == nil {
		profiles = r // profiles/ itself may be a symlink: lift follows it
	} else if os.IsNotExist(err) {
		// no profiles/ yet: any <name>/ under it is creatable, and a
		// write there mkdirs its way; no listing to do
		return []lift{{lexical: profiles, resolved: profiles}}
	} else {
		return nil
	}
	// profiles/ exists: the fallback lift covers a missing <name>/; a linked
	// dir lifts only when it resolves strictly under profiles/, so a link
	// at/into the jas home or outside lifts nothing.
	out := []lift{{lexical: profiles, resolved: profiles}}
	entries, err := os.ReadDir(profiles)
	if err != nil {
		return out[:0]
	}
	for _, e := range entries {
		dir := filepath.Join(profiles, e.Name())
		r, err := evalExisting(dir)
		if err != nil {
			continue // dangling link on the way: no lift
		}
		if !within(profiles, r) || r == jasHome || r == profiles {
			continue // linked at/into the jas home or profiles itself
		}
		if fi, err := os.Stat(r); err == nil && fi.IsDir() {
			out = append(out, lift{lexical: dir, resolved: r})
		}
		// a plain file where a profile dir would go lifts nothing either
	}
	return out
}

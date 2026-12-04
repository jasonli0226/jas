package core

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// DefaultMaxOutput is the tool output cap in bytes when ExecPolicy.MaxOutput is 0.
const DefaultMaxOutput = 32768

// OutputLimit returns the effective tool output cap.
func (p ExecPolicy) OutputLimit() int {
	if p.MaxOutput <= 0 {
		return DefaultMaxOutput
	}
	return p.MaxOutput
}

// FindRoot returns the git top-level directory containing cwd, or cwd itself
// when cwd is not inside a git repository.
func FindRoot(cwd string) string {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return cwd
	}
	if root := strings.TrimSpace(string(out)); root != "" {
		return root
	}
	return cwd
}

// Resolve maps a tool-supplied path to an absolute, symlink-free path inside
// Root. Relative paths are joined with Root. For a path that does not exist
// yet, the nearest existing ancestor is resolved and the rest re-appended.
//
// Resolve serves write and edit, so it applies the full deny floor, with
// these exceptions outside Root: a path that resolves inside the active
// profile's skills (own or inherited) or memory directory, or inside any
// profile directory under the jas home (JasHome; see profileWrite), is
// allowed through the floor. A leading ~/ is expanded first, as
// ResolveRead does. ResolveRead never uses the home lift: reads under the
// jas home outside the skills and memory lifts stay denied.
func (p ExecPolicy) Resolve(path string) (string, error) {
	return p.resolve(path, true)
}

// resolve is Resolve; lifts the home write lifts only when forWrite.
func (p ExecPolicy) resolve(path string, forWrite bool) (string, error) {
	p.liftHome = false
	path = expandHome(path)
	resolved, err := p.resolveInRoot(path)
	if err == nil {
		err = p.checkDeny(path, resolved)
	}
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, errOutsideRoot) && !errors.Is(err, errDenied) {
		return "", err
	}
	if forWrite {
		if abs, ok, werr := p.profileWrite(path, true); ok {
			return abs, werr
		}
	} else {
		// Read path: only the skills and memory lifts may serve it; the
		// home lifts never do, so reads of a profile's AGENTS.md,
		// config.json or of an inactive profile stay denied.
		if abs, ok, werr := p.profileWrite(path, false); ok {
			return abs, werr
		}
	}
	return "", err
}

var errOutsideRoot = errors.New("path outside project root")

// resolveInRoot is Resolve without the deny check.
func (p ExecPolicy) resolveInRoot(path string) (string, error) {
	if p.Root == "" {
		return "", errors.New("project root not set")
	}
	root, err := filepath.EvalSymlinks(p.Root)
	if err != nil {
		return "", fmt.Errorf("project root %s: %w", p.Root, err)
	}
	abs := path
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(root, abs)
	}
	resolved, err := evalExisting(filepath.Clean(abs))
	if err != nil {
		return "", err
	}
	if !within(root, resolved) {
		return "", fmt.Errorf("%w: %s", errOutsideRoot, path)
	}
	return resolved, nil
}

// ResolveRead is Resolve for read-only tools: an absolute path inside one of
// ReadRoots is allowed too. There the deny floor applies with the read root
// standing in for the project root, so a skill's .env stays denied. A path
// in the project that the full floor denies may still be read through a
// lifted scope (the active profile's skills or memory when the project
// holds the jas home, or p itself when it came from ProfileScope). It never
// uses the home write lift: reads of a profile's AGENTS.md, config.json or
// of an inactive profile stay denied.
func (p ExecPolicy) ResolveRead(path string) (string, error) {
	path = expandHome(path)
	resolved, err := p.resolve(path, false)
	var abs string
	var scope ExecPolicy
	switch {
	case err == nil:
		return resolved, nil
	case errors.Is(err, errOutsideRoot) && filepath.IsAbs(path):
		a, rerr := evalExisting(filepath.Clean(path))
		if rerr != nil {
			return "", rerr
		}
		s, ok := p.readRoot(a)
		if !ok {
			return "", err
		}
		abs, scope = a, s
	case errors.Is(err, errDenied):
		a, rerr := p.resolveInRoot(path)
		if errors.Is(rerr, errOutsideRoot) { // denied in a profile lift
			return "", err
		}
		if rerr != nil {
			return "", rerr
		}
		s, ok := p.liftedScope(a)
		if !ok {
			return "", err
		}
		abs, scope = a, s
	default:
		return "", err
	}
	if err := scope.checkDeny(path, abs); err != nil {
		return "", err
	}
	return abs, nil
}

// liftedScope returns the profile-lifted read scope for abs: p itself when it
// is one, or the read root inside the active profile's skills or memory
// holding abs.
func (p ExecPolicy) liftedScope(abs string) (ExecPolicy, bool) {
	if p.liftHome {
		return p, true
	}
	scope, ok := p.readRoot(abs)
	return scope, ok && scope.liftHome
}

// expandHome turns a leading ~/ (how the skill catalog writes home paths)
// into the home directory, and on Windows ~\ too, the form a model may
// rewrite it to; other paths are returned as they are.
func expandHome(path string) string {
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok {
		rest, ok = strings.CutPrefix(path, "~"+string(filepath.Separator))
	}
	if !ok {
		return path
	}
	if h := homeDir(); h != "" {
		return filepath.Join(h, filepath.FromSlash(rest))
	}
	return path
}

// ReadScope returns the policy for walking or listing under resolved: p
// inside the project, or p rooted at the read root that holds resolved. A
// read root inside the active profile's skills or memory wins over the
// project, so they stay readable when the project holds the jas home.
func (p ExecPolicy) ReadScope(resolved string) ExecPolicy {
	if scope, ok := p.liftedScope(resolved); ok {
		return scope
	}
	if root, err := filepath.EvalSymlinks(p.Root); err == nil && within(root, resolved) {
		return p
	}
	if scope, ok := p.readRoot(resolved); ok {
		return scope
	}
	return p
}

// readRoot returns p rooted at the read root holding abs. A read root inside
// the active profile's skills or memory gets liftHome, so its DenyMatcher
// lets reads through the jas home floor in those directories (and only
// there). When that read root is in the project, projectRoot keeps the
// project's relative patterns in force.
func (p ExecPolicy) readRoot(abs string) (ExecPolicy, bool) {
	ls := p.lifts()
	project, perr := filepath.EvalSymlinks(p.Root)
	for _, r := range p.ReadRoots {
		if within(r, abs) {
			scope := p
			scope.Root, scope.ReadRoots, scope.projectRoot = r, nil, ""
			scope.liftHome = liftedRoot(ls, r)
			if scope.liftHome && perr == nil && within(project, r) {
				scope.projectRoot = project
			}
			return scope, true
		}
	}
	return ExecPolicy{}, false
}

// liftedRoot reports whether the read root r lies inside one of ls.
func liftedRoot(ls []lift, r string) bool {
	for _, l := range ls {
		if within(l.resolved, r) {
			return true
		}
	}
	return false
}

// evalExisting resolves symlinks of the longest existing prefix of path and
// re-appends the missing tail.
func evalExisting(path string) (string, error) {
	var tail []string
	cur := path
	for {
		r, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				r = filepath.Join(r, tail[i])
			}
			return r, nil
		}
		if !os.IsNotExist(err) {
			return "", err
		}
		if _, lerr := os.Lstat(cur); lerr == nil {
			return "", fmt.Errorf("path is a dangling symlink: %s", cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func within(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

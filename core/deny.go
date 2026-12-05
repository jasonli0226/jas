package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// DenyFloor is the always-on deny list for file tools; ExecPolicy.Deny only
// adds to it. Patterns match the resolved path relative to Root, lower-cased
// so case-insensitive filesystems cannot dodge them; absolute patterns match
// the absolute path (jas run adds its own home this way when JAS_HOME moves
// it out of ~/.jas). The "~/" patterns match
// the absolute path under $HOME, so for file tools they only matter when the
// root is or contains $HOME (confinement refuses everything else first);
// otherwise they act through the shell tool's best-effort filter.
var DenyFloor = []string{
	".env*", "**/.env", "**/.env.*", "secrets/**", "**/secrets/**", "**/*.pem", "**/id_rsa*",
	"**/*.p12", "**/.git-credentials", "~/.aws/**", "~/.ssh/**", JasHomeFloor,
}

// JasHomeFloor is the deny floor entry for the jas home (auth, config,
// trust). Read scopes inside the active profile's skills (own or inherited)
// or memory lift it in those directories only, and Resolve lifts it for
// writes there (profileWrite).
const JasHomeFloor = "~/.jas/**"

// checkDeny returns the policy error when the resolved path is denied.
func (p ExecPolicy) checkDeny(original, resolved string) error {
	if p.Denied(resolved) {
		return fmt.Errorf("%w: %s", errDenied, original)
	}
	return nil
}

var errDenied = errors.New("path denied by policy")

// PolicyRetryHint ends every policy refusal a tool returns, so the model
// reads the refusal as a wall rather than a spelling to fix (#340).
const PolicyRetryHint = "this is not a syntax problem — do not retry with another spelling or tool"

// IsPolicyRefusal reports whether err is a path refused by policy: outside
// the project root, or under the deny floor.
func IsPolicyRefusal(err error) bool {
	return errors.Is(err, errOutsideRoot) || errors.Is(err, errDenied)
}

// Denied reports whether abs, or what it resolves to through symlinks, matches
// the deny floor or the policy's extra patterns. On a lifted scope, a
// spelling of abs that resolves inside the active profile's skills or
// memory is checked as lifted (a symlinked jas home or $HOME spells it
// differently), while the resolved path is always checked on its own.
func (p ExecPolicy) Denied(abs string) bool {
	match := p.denyMatch()
	r, err := filepath.EvalSymlinks(abs)
	into := err == nil && holdsAny(match.lifts, filepath.Clean(r))
	if match.check(abs, into) {
		return true
	}
	return err == nil && match.check(r, false)
}

// DenyMatcher returns a lexical check for absolute paths with the root and
// home computed once. Use it when walking a tree: WalkDir does not follow
// symlinks, so no resolution is needed. Denied also resolves symlinks.
//
// On a read scope from readRoot or ProfileScope (liftHome), a path inside
// the active profile's skills (own or inherited) or memory (as spelled or
// as resolved, see profileLift and inheritedLifts) is checked without JasHomeFloor and HomeDeny; every other
// pattern still applies. The base policy never lifts anything, so neither does
// DeniedToken; Resolve lifts only through profileWrite's own scope.
func (p ExecPolicy) DenyMatcher() func(abs string) bool {
	m := p.denyMatch()
	return func(abs string) bool { return m.check(abs, false) }
}

// denyMatcher is DenyMatcher's state: the patterns with and without the
// jas home floor and where the lifts apply.
type denyMatcher struct {
	root, home, project string
	pats, lifted        []string
	lifts               []lift
}

func (p ExecPolicy) denyMatch() denyMatcher {
	root, err := filepath.EvalSymlinks(p.Root)
	if err != nil {
		root = p.Root
	}
	m := denyMatcher{root: root, home: homeDir(), pats: append(append([]string{}, DenyFloor...), p.Deny...)}
	if !p.liftHome {
		return m
	}
	ls := p.lifts()
	if len(ls) == 0 && len(p.homeLift) == 0 {
		return m
	}
	// The lifted patterns apply inside the profile lifts (read scopes and
	// liftedWrite on a skills or memory lift) and inside p.homeLift
	// (liftedWrite on a home lift): both hold the checked path there, and
	// nothing else. Never set elsewhere: reads, walks and the shell filter
	// keep the full floor.
	m.lifts = append(append([]lift{}, ls...), p.homeLift...)
	m.lifted, m.project = withoutHomeDeny(m.pats, p.HomeDeny), p.projectRoot
	return m
}

// check matches abs, lifted when it lies in the profile skills or memory or
// force is set (Denied: abs resolves there).
func (m denyMatcher) check(abs string, force bool) bool {
	abs = filepath.Clean(abs)
	use := m.pats
	if m.lifted != nil && (force || holdsAny(m.lifts, abs)) {
		use = m.lifted
	}
	if m.project != "" && matchDeny(use, m.project, m.home, abs) {
		return true
	}
	return matchDeny(use, m.root, m.home, abs)
}

// withoutHomeDeny returns pats without JasHomeFloor and homeDeny.
func withoutHomeDeny(pats []string, homeDeny string) []string {
	out := make([]string, 0, len(pats))
	for _, pat := range pats {
		if pat == JasHomeFloor || (homeDeny != "" && pat == homeDeny) {
			continue
		}
		out = append(out, pat)
	}
	return out
}

// DeniedToken applies Denied to a shell word: ~ and relative forms are
// expanded first. Best-effort only; the shell can always build paths it hides.
func (p ExecPolicy) DeniedToken(tok string) bool {
	p.liftHome = false // the shell filter keeps the full floor
	home := homeDir()
	if tok == "~" || strings.HasPrefix(tok, "~/") {
		tok = home + tok[1:]
	}
	if tok == "" {
		return false
	}
	if !filepath.IsAbs(tok) {
		// Join through the resolved root: EvalSymlinks inside Denied
		// cannot undo a spelled-but-unresolved root (/var vs /private/var).
		root, err := filepath.EvalSymlinks(p.Root)
		if err != nil {
			root = p.Root
		}
		tok = filepath.Join(root, tok)
	}
	return p.Denied(tok)
}

// RedactSkipped reports whether abs matches the redact_skip_paths globs.
func (p ExecPolicy) RedactSkipped(abs string) bool {
	root, err := filepath.EvalSymlinks(p.Root)
	if err != nil {
		root = p.Root
	}
	if !within(root, abs) {
		return false
	}
	rel, err := filepath.Rel(root, abs)
	return err == nil && matchAny(p.RedactSkip, filepath.ToSlash(rel))
}

func matchDeny(pats []string, root, home, abs string) bool {
	rel := ""
	if within(root, abs) {
		if r, err := filepath.Rel(root, abs); err == nil {
			rel = strings.ToLower(filepath.ToSlash(r))
		}
	}
	lowAbs := strings.ToLower(filepath.ToSlash(abs))
	for _, pat := range pats {
		pat = strings.ToLower(pat)
		if rest, ok := strings.CutPrefix(pat, "~/"); ok {
			if home == "" {
				continue
			}
			pat = strings.ToLower(filepath.ToSlash(home)) + "/" + rest
			if ok, _ := doublestar.Match(pat, lowAbs); ok {
				return true
			}
			continue
		}
		if filepath.IsAbs(filepath.FromSlash(pat)) {
			if ok, _ := doublestar.Match(pat, lowAbs); ok {
				return true
			}
			continue
		}
		if rel == "" {
			continue
		}
		if ok, _ := doublestar.Match(pat, rel); ok {
			return true
		}
	}
	return false
}

// homeDir is the symlink-free $HOME, or "" when unknown.
func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(h); err == nil {
		return r
	}
	return h
}

package core

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
)

// WriteAllowed reports whether write and edit may change the resolved
// absolute path. With no Writes everything is allowed; otherwise the
// Root-relative slash path must match every glob of some rule. Matching is
// case-sensitive so an allow-list never widens on case.
func (p ExecPolicy) WriteAllowed(resolved string) bool {
	if p.Writes == nil {
		return true
	}
	root, err := filepath.EvalSymlinks(p.Root)
	if err != nil {
		root = p.Root
	}
	if !filepath.IsAbs(resolved) || !within(root, resolved) {
		return false
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return false
	}
	return MatchWriteRules(p.Writes, filepath.ToSlash(rel))
}

// ProtectedBy returns the first Protect rule matching the resolved absolute
// path. Unlike WriteAllowed it does not depend on Writes: protection holds
// in a session with no write limit. Matching ignores case where the
// filesystem does (macOS, Windows), so a protected file cannot be reached by
// a differently cased path, as with the deny floor.
func (p ExecPolicy) ProtectedBy(resolved string) (ProtectRule, bool) {
	if len(p.Protect) == 0 {
		return ProtectRule{}, false
	}
	rel, ok := p.RelPath(resolved)
	if !ok {
		return ProtectRule{}, false
	}
	return protectMatchOn(runtime.GOOS, p.Protect, rel)
}

// protectMatchOn is the first rule matching the root-relative slash path rel,
// with the OS named so the case rule is tested on any OS.
func protectMatchOn(goos string, rules []ProtectRule, rel string) (ProtectRule, bool) {
	fold := foldsCase(goos)
	if fold {
		rel = strings.ToLower(rel)
	}
	for _, r := range rules {
		glob := r.Glob
		if fold {
			glob = strings.ToLower(glob)
		}
		if ok, _ := doublestar.Match(glob, rel); ok {
			return r, true
		}
	}
	return ProtectRule{}, false
}

// RelPath returns the Root-relative slash path of the resolved absolute
// path, or false when it lies outside the (symlink-resolved) root.
func (p ExecPolicy) RelPath(resolved string) (string, bool) {
	root, err := filepath.EvalSymlinks(p.Root)
	if err != nil {
		root = p.Root
	}
	if !filepath.IsAbs(resolved) || !within(root, resolved) {
		return "", false
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

// ProtectMessage is the tool error for a write or edit refused by r; rel is
// the root-relative slash path.
func ProtectMessage(rel string, r ProtectRule) string {
	if r.Regenerate != "" {
		return fmt.Sprintf("%s is generated; run: %s", rel, r.Regenerate)
	}
	return fmt.Sprintf("%s is protected by .jas/scenario.yaml (%s)", rel, r.Glob)
}

// MatchWriteRules reports whether the repo-relative slash path rel matches
// every glob of at least one rule.
func MatchWriteRules(rules []WriteRule, rel string) bool {
	for _, r := range rules {
		if len(r.All) == 0 {
			continue
		}
		all := true
		for _, g := range r.All {
			if ok, _ := doublestar.Match(g, rel); !ok {
				all = false
				break
			}
		}
		if all {
			return true
		}
	}
	return false
}

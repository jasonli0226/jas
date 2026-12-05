package skills

import (
	"path/filepath"
)

// ProjectSources lists the project skills directories, confined to root:
// .agents/skills (the cross-agent location pi and opencode share), then
// .claude/skills (where existing Claude Code skills live).
func ProjectSources(root string) []Source {
	confine := root
	if r, err := filepath.EvalSymlinks(root); err == nil {
		confine = r
	}
	return []Source{
		{Dir: filepath.Join(root, ".agents", "skills"), Scope: Project, Confine: confine},
		{Dir: filepath.Join(root, ".claude", "skills"), Scope: Project, Confine: confine},
	}
}

// ProfileSources lists the active profile's skills directory, the only
// user-level place skills are read from besides the built-in manual. A skill
// resolving outside jasHome is warned about; an empty jasHome disables that
// check.
func ProfileSources(profileSkills, jasHome string) []Source {
	realHome := jasHome
	if r, err := filepath.EvalSymlinks(jasHome); err == nil && jasHome != "" {
		realHome = r
	}
	return []Source{{Dir: profileSkills, Scope: User, WarnOutside: realHome}}
}

// BuiltinSources lists jas's built-in manual skills directory. Put it after
// the profile and project sources so a same-named skill overrides it. An
// empty dir contributes nothing.
func BuiltinSources(manualDir string) []Source {
	if manualDir == "" {
		return nil
	}
	return []Source{{Dir: manualDir, Scope: User}}
}

package sessions

import (
	"path/filepath"
	"time"
)

// excludeLine hides the records from git status in the main checkout.
const excludeLine = "/.jas/sessions/"

const gitTimeout = 5 * time.Second

// Dir returns the records directory for the project at root: the main
// checkout's .jas/sessions (so linked worktrees share it), or root's own
// when root is not in a git repository. Inside git it makes sure the
// directory is listed in info/exclude.
func Dir(root string) (string, error) {
	main, common, ok := mainRoot(root)
	if !ok {
		return filepath.Join(root, ".jas", "sessions"), nil
	}
	if err := ensureExcluded(filepath.Join(common, "info", "exclude")); err != nil {
		return "", err
	}
	return filepath.Join(main, ".jas", "sessions"), nil
}

// MainRoot returns the main checkout of the repository holding root (the
// directory above the .git common dir), or root itself outside git.
func MainRoot(root string) string {
	main, _, _ := mainRoot(root)
	return main
}

// mainRoot also returns the git common dir; ok is false outside git.
func mainRoot(root string) (main, common string, ok bool) {
	common, ok = gitCommonDir(root)
	if !ok {
		return root, "", false
	}
	main = root
	if filepath.Base(common) == ".git" {
		main = filepath.Dir(common)
	}
	return main, common, true
}

// ignoreFile ignores everything in the records directory, itself included,
// so a repository created after the chat started never picks the records up.
const (
	ignoreFile    = ".gitignore"
	ignoreContent = "*\n"
)

// ensureIgnored writes dir's ignoreFile unless one is there.

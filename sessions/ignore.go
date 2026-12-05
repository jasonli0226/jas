package sessions

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func ensureIgnored(dir string) error {
	p := filepath.Join(dir, ignoreFile)
	if _, err := os.Stat(p); err == nil || !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return os.WriteFile(p, []byte(ignoreContent), 0o644)
}

// gitCommonDir is the repository's shared git dir, or false outside git.
func gitCommonDir(root string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), gitTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--path-format=absolute", "--git-common-dir").Output()
	if err != nil { // git before 2.31 has no --path-format; its answer may be relative
		out, err = exec.CommandContext(ctx, "git", "-C", root, "rev-parse", "--git-common-dir").Output()
	}
	if err != nil {
		return "", false
	}
	return CommonDirFromOutput(root, string(out)), true
}

// CommonDirFromOutput turns `git rev-parse --git-common-dir` output, which
// older git prints relative to root, into an absolute path.
func CommonDirFromOutput(root, out string) string {
	p := strings.TrimSpace(out)
	if !filepath.IsAbs(p) {
		p = filepath.Join(root, p)
	}
	return filepath.Clean(p)
}

// ensureExcluded appends excludeLine to path unless a line already equals it.
func ensureExcluded(path string) error {
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == excludeLine {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	prefix := ""
	if len(b) > 0 && !strings.HasSuffix(string(b), "\n") {
		prefix = "\n"
	}
	_, werr := f.WriteString(prefix + excludeLine + "\n")
	return errors.Join(werr, f.Close())
}

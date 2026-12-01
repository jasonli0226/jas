package main

import (
	"bufio"
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/internal/assert"
)

func gitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v: %s", args, err, out)
	}
}

// gitRepo makes a committed repository with a few files and an AGENTS.md.
func gitRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, body := range map[string]string{"core/a.go": "package core\n", "cmd/b.go": "package cmd\n", "AGENTS.md": "be nice\n"} {
		assert.NoErr(t, os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755))
		assert.NoErr(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	gitIn(t, dir, "init", "-q")
	gitIn(t, dir, "add", ".")
	gitIn(t, dir, "commit", "-q", "-m", "init")
	return dir
}

// loadCtx runs the trust decision for root, answering a prompt with input.
func loadCtx(t *testing.T, root, home string, interactive, flagTrust bool, input string) projectContext {
	t.Helper()
	in := bufio.NewReader(strings.NewReader(input))
	ask := func(p string) string { return askLine(context.Background(), in, &bytes.Buffer{}, p) }
	pc, err := loadProjectContext(root, home, nil, nil, profileState{}, interactive, flagTrust, ask, func(s string) string { return s }, func(string) {})
	assert.NoErr(t, err)
	return pc
}

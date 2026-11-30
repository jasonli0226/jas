package scenario

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jasonli0226/jas-agent/core"
)

type ranCall struct{ dir, cmd string }

// scriptedRun is a fake tools.RunShell: it records each call and answers
// with the next scripted (code, output), or (0, "") when the script is done.
type scriptedRun struct {
	calls  []ranCall
	codes  []int
	output []string
}

func (s *scriptedRun) run(_ context.Context, dir, cmd string, _ []string, out io.Writer) (int, error) {
	i := len(s.calls)
	s.calls = append(s.calls, ranCall{dir, cmd})
	if i >= len(s.codes) {
		return 0, nil
	}
	_, _ = io.WriteString(out, s.output[i])
	if s.codes[i] != 0 {
		return s.codes[i], fmt.Errorf("exit status %d", s.codes[i])
	}
	return 0, nil
}

type logged struct {
	typ  string
	data map[string]any
}

type memLog struct{ recs []logged }

func (l *memLog) Append(typ string, data any) error {
	m, _ := data.(map[string]any)
	l.recs = append(l.recs, logged{typ, m})
	return nil
}
func (l *memLog) AppendID(typ string, data any) (string, error) { return "", l.Append(typ, data) }
func (l *memLog) AppendSync(typ string, data any) error         { return l.Append(typ, data) }
func (l *memLog) Sync() error                                   { return nil }
func (l *memLog) Close() error                                  { return nil }

// realRoot is a temp dir with symlinks resolved, as ExecPolicy.Resolve
// returns paths.
func realRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestQuoteArg(t *testing.T) {
	for _, c := range []struct {
		in      string
		windows bool
		want    string
	}{
		{"it's.ts", false, `'it'\''s.ts'`},
		{"src/my file.ts", false, `'src/my file.ts'`},
		{"my file.ts", true, `"my file.ts"`},
	} {
		if got := QuoteArg(c.in, c.windows); got != c.want {
			t.Errorf("QuoteArg(%q, %v) = %s, want %s", c.in, c.windows, got, c.want)
		}
	}
}

func TestEditChecker_MatchAndSubstitute(t *testing.T) {
	root := realRoot(t)
	fake := &scriptedRun{}
	c := &EditChecker{Checks: []EditCheck{{Glob: "**/*.ts", Run: "fmt --check {file}"}}, Log: &memLog{}, Run: fake.run}
	err := c.Hook()(context.Background(), core.ExecPolicy{Root: root}, filepath.Join(root, "src", "my file.ts"))
	if err != nil {
		t.Fatal(err)
	}
	want := []ranCall{{root, "fmt --check 'src/my file.ts'"}}
	if len(fake.calls) != 1 || fake.calls[0] != want[0] {
		t.Fatalf("calls = %v, want %v", fake.calls, want)
	}
}

func TestEditChecker_NoMatchNoRun(t *testing.T) {
	root := realRoot(t)
	fake := &scriptedRun{}
	log := &memLog{}
	c := &EditChecker{Checks: []EditCheck{{Glob: "**/*.ts", Run: "fmt {file}"}}, Log: log, Run: fake.run}
	if err := c.Hook()(context.Background(), core.ExecPolicy{Root: root}, filepath.Join(root, "README.md")); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 0 || len(log.recs) != 0 {
		t.Fatalf("calls = %v, log = %v; want none", fake.calls, log.recs)
	}
}

func TestEditChecker_FirstFailureStops(t *testing.T) {
	root := realRoot(t)
	fake := &scriptedRun{codes: []int{1}, output: []string{"bad format\n"}}
	log := &memLog{}
	c := &EditChecker{
		Checks: []EditCheck{{Glob: "**/*.ts", Run: "fmt --check {file}"}, {Glob: "*.ts", Run: "lint {file}"}},
		Log:    log, Run: fake.run,
		Redact: func(s string) string { return strings.ReplaceAll(s, "format", "[R]") },
	}
	err := c.Hook()(context.Background(), core.ExecPolicy{Root: root}, filepath.Join(root, "a.ts"))
	if err == nil {
		t.Fatal("want an error")
	}
	if !strings.Contains(err.Error(), "edit_check failed: fmt --check 'a.ts' (exit 1)") || !strings.Contains(err.Error(), "bad [R]") {
		t.Fatalf("error = %q", err)
	}
	if len(fake.calls) != 1 {
		t.Fatalf("calls = %v, want only the first check", fake.calls)
	}
	if len(log.recs) != 1 || log.recs[0].typ != core.EvEditCheckRan {
		t.Fatalf("log = %v, want one %s", log.recs, core.EvEditCheckRan)
	}
	d := log.recs[0].data
	if d["rolled_back"] != true || d["exit_code"] != 1 || d["path"] != "a.ts" ||
		d["cmd"] != "fmt --check 'a.ts'" || d["output"] != "bad [R]\n" {
		t.Fatalf("event = %v", d)
	}
	if _, ok := d["duration_ms"]; !ok {
		t.Fatalf("event has no duration_ms: %v", d)
	}
}

func TestEditChecker_PassLogsNotRolledBack(t *testing.T) {
	root := realRoot(t)
	log := &memLog{}
	c := &EditChecker{Checks: []EditCheck{{Glob: "*.go", Run: "vet {file}"}}, Log: log, Run: (&scriptedRun{}).run}
	if err := c.Hook()(context.Background(), core.ExecPolicy{Root: root}, filepath.Join(root, "a.go")); err != nil {
		t.Fatal(err)
	}
	if len(log.recs) != 1 || log.recs[0].data["rolled_back"] != false || log.recs[0].data["exit_code"] != 0 {
		t.Fatalf("log = %v", log.recs)
	}
}

func TestEditChecker_ConfigFromRealPath(t *testing.T) {
	root := realRoot(t)
	sub := filepath.Join(root, "web")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sub, ".fmtrc"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "app.ts")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A formatter that resolves its config next to the file it checks.
	run := func(_ context.Context, dir, cmd string, _ []string, out io.Writer) (int, error) {
		arg := strings.Trim(strings.TrimPrefix(cmd, "fmt "), "'")
		if _, err := os.Stat(filepath.Join(dir, filepath.Dir(arg), ".fmtrc")); err != nil {
			_, _ = io.WriteString(out, "no config")
			return 2, err
		}
		return 0, nil
	}
	c := &EditChecker{Checks: []EditCheck{{Glob: "**/*.ts", Run: "fmt {file}"}}, Log: &memLog{}, Run: run}
	if err := c.Hook()(context.Background(), core.ExecPolicy{Root: root}, file); err != nil {
		t.Fatal(err)
	}
}

func TestEditChecker_HookNilWithoutChecks(t *testing.T) {
	if (&EditChecker{}).Hook() != nil {
		t.Fatal("want a nil hook without checks")
	}
}

func TestEditChecker_WorkerRoot(t *testing.T) {
	worktree := realRoot(t)
	fake := &scriptedRun{}
	c := &EditChecker{Checks: []EditCheck{{Glob: "**/*.ts", Run: "fmt {file}"}}, Log: &memLog{}, Run: fake.run}
	err := c.Hook()(context.Background(), core.ExecPolicy{Root: worktree}, filepath.Join(worktree, "pkg", "x.ts"))
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 || fake.calls[0] != (ranCall{worktree, "fmt 'pkg/x.ts'"}) {
		t.Fatalf("calls = %v", fake.calls)
	}
}

func TestEditChecker_LeadingDashNotAFlag(t *testing.T) {
	root := realRoot(t)
	fake := &scriptedRun{}
	c := &EditChecker{Checks: []EditCheck{{Glob: "*.ts", Run: "fmt {file}"}}, Log: &memLog{}, Run: fake.run}
	if err := c.Hook()(context.Background(), core.ExecPolicy{Root: root}, filepath.Join(root, "--plugin=x.ts")); err != nil {
		t.Fatal(err)
	}
	if len(fake.calls) != 1 || fake.calls[0].cmd != "fmt './--plugin=x.ts'" {
		t.Fatalf("calls = %v", fake.calls)
	}
}

func TestEditChecker_OutputTailCapped(t *testing.T) {
	root := realRoot(t)
	long := strings.Repeat("x", 3*editCheckOutput) + "END"
	fake := &scriptedRun{codes: []int{1}, output: []string{long}}
	c := &EditChecker{Checks: []EditCheck{{Glob: "*.ts", Run: "fmt {file}"}}, Log: &memLog{}, Run: fake.run}
	err := c.Hook()(context.Background(), core.ExecPolicy{Root: root}, filepath.Join(root, "a.ts"))
	if err == nil || !strings.HasSuffix(err.Error(), "END") || len(err.Error()) > editCheckOutput+200 {
		t.Fatalf("error length %d, want the last %d bytes", len(fmt.Sprint(err)), editCheckOutput)
	}
}

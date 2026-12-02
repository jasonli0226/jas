package scenario

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/bmatcuk/doublestar/v4"
	"github.com/jasonli0226/jas-agent/core"
)

// editCheckOutput is the output tail kept from a failing edit_check: it is
// a per-edit tool error, so it stays short.
const editCheckOutput = 4 * 1024

// EditChecker runs the scenario's edit_check commands after a write or
// edit; its Hook is core.Executor.PostWrite.
type EditChecker struct {
	Checks  []EditCheck
	Env     []string // tools.ShellEnv(policy.Env)
	Log     core.EventLog
	Redact  func(string) string
	Run     func(ctx context.Context, dir, cmd string, env []string, out io.Writer) (int, error) // tools.RunShell
	Windows bool
}

// Hook returns the post-write hook, or nil when there are no checks. Each
// check whose glob matches the root-relative path runs in the root, in file
// order, until one fails; that failure is the returned error.
func (c *EditChecker) Hook() func(ctx context.Context, p core.ExecPolicy, resolved string) error {
	if len(c.Checks) == 0 {
		return nil
	}
	return func(ctx context.Context, p core.ExecPolicy, resolved string) error {
		rel, ok := p.RelPath(resolved)
		if !ok {
			// Out of the root: writeTarget resolves against the same root, so
			// this does not happen today; an edit check never sees such a path.
			return nil
		}
		for _, ec := range c.Checks {
			if hit, _ := doublestar.Match(ec.Glob, rel); !hit {
				continue
			}
			if err := c.check(ctx, p.Root, rel, ec); err != nil {
				return err
			}
		}
		return nil
	}
}

// check runs one edit_check on rel and logs edit_check_ran.
func (c *EditChecker) check(ctx context.Context, root, rel string, ec EditCheck) error {
	arg := rel
	if strings.HasPrefix(arg, "-") { // never let a file name read as a flag
		arg = "./" + arg
	}
	spec := core.CheckSpec{
		Cmd: strings.ReplaceAll(ec.Run, "{file}", QuoteArg(arg, c.Windows)),
		Dir: root, Env: c.Env, Timeout: DefaultEditCheckTimeout, MaxOutput: editCheckOutput,
	}
	res := core.RunCheck(ctx, spec, c.Run)
	failed := res.ExitCode != 0
	out := res.Output
	if c.Redact != nil {
		out = c.Redact(out)
	}
	if c.Log != nil {
		// A log failure must not roll back a good write; the session log
		// reports its own write errors.
		_ = c.Log.Append(core.EvEditCheckRan, map[string]any{
			"path": rel, "cmd": spec.Cmd, "exit_code": res.ExitCode,
			"duration_ms": res.Duration.Milliseconds(), "rolled_back": failed, "output": out,
		})
	}
	if !failed {
		return nil
	}
	how := fmt.Sprintf("exit %d", res.ExitCode)
	if res.TimedOut {
		how = fmt.Sprintf("timed out after %s", DefaultEditCheckTimeout)
	}
	return fmt.Errorf("edit_check failed: %s (%s)\n%s", spec.Cmd, how, out)
}

// QuoteArg quotes s as one shell argument: POSIX single quotes, or double
// quotes for cmd.exe on Windows (a Windows path cannot hold a ").
func QuoteArg(s string, windows bool) string {
	if windows {
		return `"` + s + `"`
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

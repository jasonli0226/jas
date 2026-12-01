package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/jasonli0226/jas-agent/core"
)

const skillUsage = `usage:
  jas skill install [--user|--project] [--agent NAME[,NAME...]]
  jas skill remove  [--user|--project] [--agent NAME[,NAME...]]
  jas skill list
skill: the bundled jas-run skill (how another agent invokes jas run)
agents: agents (the ~/.agents / .agents skills location), claude-code`

// skillName is the only skill `jas skill` manages: the bundled jas-run
// invocation contract (#288). Arbitrary-skill installs are future work.
const skillName = "jas-run"

// skillAgents maps --agent names to a marker; the targets below decide what
// each name means per scope.
var skillAgents = map[string]bool{"agents": true, "claude-code": true}

func skillCmd(args []string) error {
	if len(args) == 0 {
		return usageErr("%s", skillUsage)
	}
	user, project := true, false // --user is the default scope
	var agentNames string
	parseErr := error(nil)
	parse := func(args []string) {
		fs := flag.NewFlagSet("skill "+args[0], flag.ContinueOnError)
		fs.SetOutput(io.Discard)
		fs.BoolVar(&user, "user", true, "install into your home skill dirs")
		fs.BoolVar(&project, "project", false, "install into this project's skill dirs")
		fs.StringVar(&agentNames, "agent", "", "comma list: agents, claude-code")
		if err := fs.Parse(args[1:]); err != nil {
			parseErr = err
		}
	}
	parse(args)
	if parseErr != nil {
		return usageErr("%s", skillUsage)
	}
	var names []string
	if agentNames != "" {
		for _, n := range strings.Split(agentNames, ",") {
			n = strings.TrimSpace(n)
			if !skillAgents[n] {
				return usageErr("unknown agent %q (want agents or claude-code)\n%s", n, skillUsage)
			}
			names = append(names, n)
		}
	} else if args[0] == "install" {
		// No --agent on an install: ask when we can, default to both.
		var err error
		names, err = chooseAgents(bufio.NewReader(os.Stdin), os.Stderr, isStdinTTY())
		if err != nil {
			return err
		}
	} else {
		names = []string{"agents", "claude-code"} // both by default
	}
	switch args[0] {
	case "install", "remove":
		if !user && !project {
			return usageErr("nothing to do: give --user or --project\n%s", skillUsage)
		}
		var dirs []string
		if user {
			dirs = append(dirs, skillUserTargets(names)...)
		}
		if project {
			dirs = append(dirs, skillProjectTargets(names)...)
		}
		if args[0] == "install" {
			return skillInstall(dirs)
		}
		return skillRemove(dirs)
	case "list":
		return skillList(append(skillUserTargets(names), skillProjectTargets(names)...))
	}
	return usageErr("unknown skill command %q\n%s", args[0], skillUsage)
}

// chooseAgents asks which agent targets an install writes into, numbered:
// the agentskills.io location, Claude Code, or both. It is used when no
// --agent was given and stdin is a terminal; otherwise it returns both, the
// scriptable default. An empty answer keeps the default too.
func chooseAgents(in *bufio.Reader, out io.Writer, tty bool) ([]string, error) {
	if !tty {
		return []string{"agents", "claude-code"}, nil
	}
	fmt.Fprintln(out, "install the jas-run skill for:")
	fmt.Fprintln(out, "  1) agents  (~/.agents / .agents skills — pi, agentskills.io clients)")
	fmt.Fprintln(out, "  2) both   (default)")
	fmt.Fprintln(out, "  3) claude-code  (~/.claude / .claude skills)")
	for {
		fmt.Fprint(out, "choose [2]: ")
		line, err := in.ReadString('\n')
		if err != nil && line == "" { // no more input: keep the default
			return []string{"agents", "claude-code"}, nil
		}
		switch strings.TrimSpace(line) {
		case "", "2":
			return []string{"agents", "claude-code"}, nil
		case "1":
			return []string{"agents"}, nil
		case "3":
			return []string{"claude-code"}, nil
		}
		fmt.Fprintln(out, "enter 1, 2 or 3")
	}
}

// isStdinTTY reports whether stdin is a terminal, so the picker asks only
// interactively; a pipe or CI keeps the non-interactive default.
func isStdinTTY() bool {
	fd := int(os.Stdin.Fd())
	st, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return st.Mode()&os.ModeCharDevice != 0 && fd > 0
}

// skillUserTargets lists the home skill dirs the named agents read. The
// agentskills.io location is created on install; ~/.claude/skills is written
// only when ~/.claude already exists, so jas never invents a Claude Code
// setup.
func skillUserTargets(names []string) []string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	var dirs []string
	for _, n := range names {
		switch n {
		case "agents":
			dirs = append(dirs, filepath.Join(home, ".agents", "skills"))
		case "claude-code":
			if dir := filepath.Join(home, ".claude"); dirExists(dir) {
				dirs = append(dirs, filepath.Join(dir, "skills"))
			}
		}
	}
	return dirs
}

// skillProjectTargets is skillUserTargets for the project: the git root's
// .agents/skills (created on install) and .claude/skills only when .claude
// exists there.
func skillProjectTargets(names []string) []string {
	root := core.FindRoot(cwd())
	var dirs []string
	for _, n := range names {
		switch n {
		case "agents":
			dirs = append(dirs, filepath.Join(root, ".agents", "skills"))
		case "claude-code":
			if dir := filepath.Join(root, ".claude"); dirExists(dir) {
				dirs = append(dirs, filepath.Join(dir, "skills"))
			}
		}
	}
	return dirs
}

func cwd() string {
	dir, err := os.Getwd()
	if err != nil {
		return "."
	}
	return dir
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// skillSource reads the embedded jas-run SKILL.md.
func skillSource() ([]byte, error) {
	src, err := fs.Sub(manualSkills, "manual")
	if err != nil {
		return nil, err
	}
	return fs.ReadFile(src, filepath.Join(skillName, "SKILL.md"))
}

// skillInstall writes the bundled skill into each dir as <dir>/jas-run,
// replacing a differing copy and leaving an identical one untouched.
func skillInstall(dirs []string) error {
	data, err := skillSource()
	if err != nil {
		return err
	}
	for _, dir := range dedup(dirs) {
		loc := filepath.Join(dir, skillName, "SKILL.md")
		if cur, err := os.ReadFile(loc); err == nil && string(cur) == string(data) {
			fmt.Printf("%s: already current\n", filepath.Join(dir, skillName))
			continue
		}
		if err := os.MkdirAll(filepath.Dir(loc), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(loc, data, 0o644); err != nil {
			return err
		}
		fmt.Printf("%s: installed\n", filepath.Join(dir, skillName))
	}
	return nil
}

// skillRemove deletes <dir>/jas-run; a target without it is a note, not an
// error. Nothing outside the jas-run directory is touched.
func skillRemove(dirs []string) error {
	for _, dir := range dedup(dirs) {
		target := filepath.Join(dir, skillName)
		if !dirExists(target) {
			fmt.Printf("%s: not installed\n", target)
			continue
		}
		if err := os.RemoveAll(target); err != nil {
			return err
		}
		fmt.Printf("%s: removed\n", target)
	}
	return nil
}

// skillList reports each target dir: whether jas-run is installed there and
// whether the copy matches the embedded one. Read-only.
func skillList(dirs []string) error {
	data, err := skillSource()
	if err != nil {
		return err
	}
	for _, dir := range dedup(dirs) {
		loc := filepath.Join(dir, skillName, "SKILL.md")
		cur, err := os.ReadFile(loc)
		switch {
		case os.IsNotExist(err):
			fmt.Printf("%s: not installed\n", filepath.Join(dir, skillName))
		case err != nil:
			return err
		case string(cur) == string(data):
			fmt.Printf("%s: installed (current)\n", filepath.Join(dir, skillName))
		default:
			fmt.Printf("%s: installed (stale)\n", filepath.Join(dir, skillName))
		}
	}
	return nil
}

func dedup(dirs []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range dirs {
		if !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

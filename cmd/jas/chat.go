package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"golang.org/x/term"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/memory"
	"github.com/jasonli0226/jas-agent/settings"
	"github.com/jasonli0226/jas-agent/tasks"
	"github.com/jasonli0226/jas-agent/tools"
	"github.com/jasonli0226/jas-agent/tui"
)

// sessionListLimit caps the sessions offered by /resume.
const sessionListLimit = 20

// tasksDir holds a chat session's background task logs, next to its events
// file.
const tasksDir = "tasks"

// isTerminal reports whether fd is a terminal; tests replace it.
var isTerminal = term.IsTerminal

type chatArgs struct {
	cont  bool   // --continue: resume this project's newest session
	name  string // --name: title for the session
	trust bool   // --trust-project
	flags map[string]string
}

// chatCmd runs the inline chat: `jas [--continue] [flags]`.
func chatCmd(ctx context.Context, args []string) error {
	ca, err := parseChat(args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, usage)
		return nil
	}
	if err != nil {
		return err
	}
	if err := onboardIfNeeded(); err != nil {
		return err
	}
	// Checked before prepare, whose trust prompt would otherwise read a pipe.
	if !isTerminal(int(os.Stdin.Fd())) || !isTerminal(int(os.Stdout.Fd())) {
		return usageErr(`the chat needs a terminal; use jas run "task"`)
	}
	e, err := prepare(ctx, ca.flags, ca.trust)
	if err != nil {
		return err
	}
	if ctx.Err() != nil { // Ctrl-C at the trust prompt: never start the chat
		return interrupted()
	}
	if e.scenarioErr != nil {
		e.warn(scenarioErrNotice(e.scenarioErr))
	}
	e.warnUnknownWindow(e.cfg.Model)
	return chatExit(ctx, tui.Run(ctx, &chatBackend{e: e, memFresh: true}, tui.Options{
		Level: e.level, Model: e.cfg.Model, Root: e.root, Windows: runtime.GOOS == "windows", Version: version,
		Continue: ca.cont, Name: ca.name, Now: time.Now, Redact: e.red.Redact,
		Hints: e.cfg.Hints, WebTools: e.cfg.WebTools,
	}, os.Stdin, os.Stdout))
}

// chatExit maps the program being killed by a cancelled ctx (a signal) to the
// interrupted exit code, which report prints nothing for.
func chatExit(ctx context.Context, err error) error {
	return chatExitWarn(ctx, err, func(w string) {
		if reportRedactor != nil {
			w = reportRedactor.Redact(w)
		}
		fmt.Fprintln(os.Stderr, core.Sanitize("jas: "+w))
	})
}

// chatExitWarn is chatExit with the warning sink: errors that came with the
// kill (closing the session failed, say) are warned about, not dropped.
func chatExitWarn(ctx context.Context, err error, warn func(string)) error {
	if ctx.Err() == nil || !errors.Is(err, tea.ErrProgramKilled) {
		return err
	}
	for _, e := range flatten(err) {
		if !errors.Is(e, tea.ErrProgramKilled) {
			warn(e.Error())
		}
	}
	return interrupted()
}

// flatten lists the leaves of a tree of errors.Join errors.
func flatten(err error) []error {
	j, ok := err.(interface{ Unwrap() []error })
	if !ok {
		return []error{err}
	}
	var out []error
	for _, e := range j.Unwrap() {
		out = append(out, flatten(e)...)
	}
	return out
}

func interrupted() error {
	return &core.ExitError{Code: core.ExitInterrupted, Reason: "interrupted"}
}

// parseName normalizes a --name value; passing it blank is a usage error.
func parseName(fs *flag.FlagSet, name string) (string, error) {
	passed := false
	fs.Visit(func(f *flag.Flag) { passed = passed || f.Name == "name" })
	name = core.NormalizeTitle(name)
	if passed && name == "" {
		return "", usageErr("--name needs a non-empty title")
	}
	return name, nil
}

// parseChat reads the chat flags: the setting flags plus --continue, --name
// and --trust-project. A task argument belongs to `jas run`.
func parseChat(args []string) (chatArgs, error) {
	fs := flag.NewFlagSet("jas", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var ca chatArgs
	fs.BoolVar(&ca.cont, "continue", false, "resume this project's newest session")
	fs.StringVar(&ca.name, "name", "", "title for the session")
	fs.BoolVar(&ca.trust, "trust-project", false, "load the project context file without asking")
	for _, k := range settings.Keys {
		if k.Flag {
			fs.String(strings.ReplaceAll(k.Name, "_", "-"), "", k.Name+" (overrides "+k.EnvName()+" and stored config)")
		}
	}
	if err := fs.Parse(args); errors.Is(err, flag.ErrHelp) {
		return ca, err
	} else if err != nil {
		return ca, usageErr("%v", err)
	}
	if fs.NArg() > 0 {
		return ca, usageErr(`unexpected argument %q; to run one task use jas run "task"`, fs.Arg(0))
	}
	var err error
	if ca.name, err = parseName(fs, ca.name); err != nil {
		return ca, err
	}
	ca.flags = map[string]string{}
	fs.Visit(func(f *flag.Flag) {
		if f.Name != "continue" && f.Name != "trust-project" && f.Name != "name" {
			ca.flags[strings.ReplaceAll(f.Name, "-", "_")] = f.Value.String()
		}
	})
	return ca, nil
}

// chatBackend is the chat's tui.Backend over the real settings, provider,
// redaction, trust decision and skills.
type chatBackend struct {
	e *env
	// envMu guards the env fields a researcher's factory reads (cfg, policy,
	// pc, red) between the chat's writers (/reload, /new's reload,
	// /profile, settings writes) and the factory, which runs on whatever
	// starts a researcher. Writers hold it across the whole change, so the
	// factory never sees half of one. Some writers (SetSetting,
	// UnsetSetting, SetDefaultModel) run on Update and are safe only
	// because /settings, /model etc. are refused while m.reloading or the
	// model is busy; a new Update-side writer must keep that guarantee or
	// take envMu itself.
	envMu sync.Mutex
	// memGuard is the chat's memory write guard, republished with the
	// memory each new session, /reload and profile switch loads; nil: off.
	memGuard atomic.Pointer[memory.Guard]
	// memFresh is true while env's memory is the one prepare just loaded:
	// the chat's first session starts on it without loading it again.
	memFresh bool
	// wrote is set when a write or edit succeeds; TakeTouched resets it.
	wrote atomic.Bool
	// checkLog is the live session's log, for /check's check_ran.
	checkLog atomic.Pointer[checkLogRef]
	// main is the live session and its task manager: a researcher of that
	// manager starts on the session's current model (after /model).
	main atomic.Pointer[liveRef]
}

// liveRef is a live session and the task manager it owns.
type liveRef struct {
	s  *core.Session
	tk *tasks.Manager
}

// loadSessionMemory reloads memory for a session about to start (/new,
// /resume), so a note or a memory setting changed since takes effect, and
// returns its warnings as notices.
func (b *chatBackend) loadSessionMemory() []string {
	if b.memFresh {
		b.memFresh = false
		return nil
	}
	b.envMu.Lock()
	defer b.envMu.Unlock()
	return b.e.refreshMemory()
}

// publishMemoryGuard makes env's memory the one the chat's sessions check
// writes against.
func (b *chatBackend) publishMemoryGuard() {
	m := b.e.mem
	if !m.on() && m.dirs.Profile != "" {
		// memory off but the dirs are known: refuse writes into the
		// profile memory outright, so the home lift's must-ask prompt
		// cannot be approved into populating unread notes.
		m.mode = memory.ModeOffRefused
	}
	b.memGuard.Store(newMemoryGuard(m, !b.e.interactive, b.e.red.Redact))
}

// checkMemoryWrite is the chat's Executor.WriteGuard: the current guard, so
// a /reload or profile switch reaches a running session.
func (b *chatBackend) checkMemoryWrite(tool, resolved string, existed bool, newContent string) error {
	g := b.memGuard.Load()
	if g == nil {
		return nil
	}
	return g.Check(tool, resolved, existed, newContent)
}

// precheckMemoryWrite is the chat's Executor.WritePrecheck, against the
// current guard like checkMemoryWrite.
func (b *chatBackend) precheckMemoryWrite(tool, resolved string) error {
	g := b.memGuard.Load()
	if g == nil {
		return nil
	}
	return g.Precheck(tool, resolved)
}

var _ tui.Backend = (*chatBackend)(nil)

// ReloadContext rediscovers skills, project context and memory for a
// session about to start (/new), so it sees what is on disk now. ask is the
// trust prompt (nil skips untrusted content). On error env is unchanged.
func (b *chatBackend) ReloadContext(ask func(string) string) ([]string, error) {
	notices, _, err := b.reloadContext(ask)
	if err != nil {
		return nil, err
	}
	b.memFresh = true // just loaded: NewSession need not load memory again
	return notices, nil
}

// reloadContext is env's reloadContext, then publishes the memory guard it
// starts on.
func (b *chatBackend) reloadContext(ask func(string) string) (notices, roots []string, err error) {
	b.envMu.Lock()
	notices, roots, err = b.e.reloadContext(ask)
	b.envMu.Unlock()
	if err != nil {
		return nil, nil, err
	}
	b.publishMemoryGuard()
	return notices, roots, nil
}

// Reload rediscovers skills and project context, then swaps the system
// prompt and skill read roots into the live session. ask is the trust
// prompt (nil skips untrusted content).
func (b *chatBackend) Reload(s *core.Session, ask func(string) string) ([]string, error) {
	notices, roots, err := b.reloadContext(ask)
	if err != nil {
		return nil, err
	}
	s.SetReadRoots(roots)
	s.SetProfileSkills(b.e.policy.ProfileSkills, b.e.policy.InheritedSkills) // the chain may have changed
	s.SetProfileMemory(b.e.policy.ProfileMemory)                             // memory may have turned on or off
	b.e.rewireScenario(s)                                                    // before SetSystem: the tools count in its overhead
	files := contextFilesMeta(b.e.pc.files)
	meta := b.e.reloadMeta(map[string]any{"context_files": files, "skills": b.e.skillList})
	if err := s.SetSystem(b.e.pc.system, meta); err != nil {
		return notices, err
	}
	return notices, nil
}

// Shell runs the owner's ! command in the project root with the owner's own
// environment: unlike the agent's shell tool, the owner typed it. The chat
// redacts its output before showing or sending it.
func (b *chatBackend) Shell(ctx context.Context, command string, out io.Writer) (int, error) {
	return tools.RunShell(ctx, b.e.root, command, os.Environ(), out)
}

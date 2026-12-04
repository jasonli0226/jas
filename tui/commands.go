package tui

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/jasonli0226/jas-agent/core"
)

const (
	waitNotice     = "wait for the reply or press Esc first"
	compactFailed  = "compaction failed: "
	maxSuggestDist = 2 // furthest typo suggest still corrects
	timeLayout     = "2006-01-02 15:04"
)

// commands are the slash commands; /skill:<name> is handled apart.
var commands = map[string]func(*Model, string) tea.Cmd{
	"help": (*Model).cmdHelp,
	"quit": (*Model).cmdQuit,
	"new": func(m *Model, _ string) tea.Cmd {
		return m.confirmStopTasks("start a new conversation", m.newSession)
	},
	"model":    (*Model).cmdModel,
	"name":     (*Model).cmdName,
	"thinking": (*Model).cmdThinking,
	"approve":  (*Model).cmdApprove,
	"allowed":  (*Model).cmdAllowed,
	"session":  (*Model).cmdSession,
	"copy":     (*Model).cmdCopy,
	"resume":   (*Model).cmdResume,
	"compact":  (*Model).startCompact,
	"reload":   (*Model).cmdReload,
	"profile":  (*Model).cmdProfile,
	"settings": (*Model).cmdSettings,
	"memory":   (*Model).cmdMemory,
	"check":    (*Model).cmdCheck,
	"bg":       (*Model).cmdBg,
	"tasks":    (*Model).cmdTasks,
}

// idleOnly commands are refused during a run. That is what keeps
// Session.SetModel, Session.SetTitle, Session.SetSystem, Session.Messages,
// Session.Compact and Live.Close off a session while its Send is running, and
// what keeps the generation steady during a run.
var idleOnly = map[string]bool{"new": true, "model": true, "name": true, "resume": true, "compact": true, "reload": true, "profile": true, "check": true}

// checkBlocked commands wait for a running scenario check, which logs to
// the current session and reads the scenario a reload or switch replaces.
var checkBlocked = map[string]bool{"new": true, "resume": true, "reload": true, "profile": true}

// parseCommand splits "/name arg..." at the first whitespace. ok is false
// for input that is not a slash command with a name.
func parseCommand(input string) (name, arg string, ok bool) {
	rest, isCmd := strings.CutPrefix(input, "/")
	if !isCmd {
		return "", "", false
	}
	name, arg = rest, ""
	if i := strings.IndexFunc(rest, unicode.IsSpace); i >= 0 {
		name, arg = rest[:i], strings.TrimSpace(rest[i:])
	}
	return name, arg, name != ""
}

// suggest returns the known name that has name as its prefix or, failing
// that, the one nearest by edit distance (at most maxSuggestDist). Ties go
// alphabetical; no match gives "".
func suggest(name string, known []string) string {
	if name == "" {
		return ""
	}
	sorted := slices.Sorted(slices.Values(known))
	for _, k := range sorted {
		if strings.HasPrefix(k, name) {
			return k
		}
	}
	best, bestDist := "", maxSuggestDist+1
	for _, k := range sorted {
		if d := levenshtein(name, k); d < bestDist {
			best, bestDist = k, d
		}
	}
	return best
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := range ra {
		cur := make([]int, len(rb)+1)
		cur[0] = i + 1
		for j := range rb {
			cost := 1
			if ra[i] == rb[j] {
				cost = 0
			}
			cur[j+1] = min(prev[j+1]+1, cur[j]+1, prev[j]+cost)
		}
		prev = cur
	}
	return prev[len(rb)]
}

// command runs a slash command. Unknown or refused ones leave the input as
// typed.
func (m *Model) command(text string) tea.Cmd {
	name, arg, _ := parseCommand(text)
	if skill, ok := strings.CutPrefix(name, "skill:"); ok {
		return m.skillCommand(skill, arg, text)
	}
	run, ok := commands[name]
	if !ok {
		return m.unknownCommand(name)
	}
	if idleOnly[name] && (m.running() || m.reloading) {
		return m.notice(waitNotice)
	}
	if (name == "new" || name == "resume") && m.bang != nil {
		return m.notice(bangWaitNotice)
	}
	if checkBlocked[name] && m.checking != nil {
		return m.notice(checkRunning)
	}
	m.input.Reset()
	return run(m, arg)
}

func (m *Model) unknownCommand(name string) tea.Cmd {
	msg := "unknown command /" + m.clean(name)
	if s := suggest(name, m.commandNames()); s != "" {
		msg += " — did you mean /" + s + "?"
	}
	return m.print(errStyle.Render(msg))
}

// skillCommand sends the skill's prompt as the user message, shown as typed
// under the skill marker.
func (m *Model) skillCommand(skill, arg, text string) tea.Cmd {
	if m.running() || m.reloading { // before SkillPrompt: a switch owns the backend
		return m.notice(waitNotice)
	}
	prompt, ok := m.b.SkillPrompt(skill, arg)
	if !ok {
		return m.unknownCommand("skill:" + skill)
	}
	m.input.Reset()
	return m.startRun(prompt, m.tr.SkillUser(skill, text))
}

// clean masks secrets and escapes control characters in one line of text.
func (m *Model) clean(s string) string { return core.Sanitize(m.o.Redact(s)) }

// notice prints dim lines, each cleaned.
func (m *Model) notice(lines ...string) tea.Cmd {
	return m.print(m.tr.Notice(dimStyle.Render(m.cleanLines(lines)))...)
}

func (m *Model) cleanLines(lines []string) string {
	out := make([]string, len(lines))
	for i, l := range lines {
		out[i] = m.clean(l)
	}
	return strings.Join(out, "\n")
}

func (m *Model) openPicker(title string, items []pickItem, onPick func(string) tea.Cmd) {
	m.openPickerC(title, items, onPick, nil)
}

// openPickerC opens a picker with a cancel handler. While a prompt holds the
// input the picker waits behind it (in the stash) and opens afterwards.
func (m *Model) openPickerC(title string, items []pickItem, onPick func(string) tea.Cmd, onCancel func() tea.Cmd) {
	p := &picker{title: title, items: items}
	if m.stash != nil && (m.approval != nil || m.ask != nil) {
		m.stash.picker, m.stash.onPick, m.stash.onCancel = p, onPick, onCancel
		return
	}
	m.picker, m.onPick, m.onPickCancel = p, onPick, onCancel
}

// onPickerKey feeds a key to the open picker and runs onPick on a choice;
// Ctrl+S on a canDefault picker also stores the choice as the default.
func (m *Model) onPickerKey(msg tea.KeyPressMsg) tea.Cmd {
	res, value := m.picker.key(msg)
	if res == pickOpen {
		return nil
	}
	onPick, onCancel, onDefault := m.onPick, m.onPickCancel, m.picker.onDefault
	m.picker, m.onPick, m.onPickCancel = nil, nil, nil
	switch res {
	case pickCancelled:
		if onCancel != nil {
			return onCancel()
		}
	case pickChosen:
		return onPick(value)
	case pickSetDefault:
		if onDefault != nil {
			return onDefault(value)
		}
	}
	return nil
}

// cmdReload rebuilds the system prompt from disk (AGENTS.md, skills) and
// swaps it into the live session. Trust prompts use the ask UI. The
// work runs on a goroutine (not spawn): spawn would mark the chat running
// and block the ask UI from opening.
func (m *Model) cmdReload(string) tea.Cmd {
	if m.reloading {
		return m.notice("reload already in progress")
	}
	if m.live == nil {
		return nil
	}
	m.reloading = true
	send, live, b := m.send, m.live, m.b
	go func() {
		ask := askVia(send)
		notices, err := b.Reload(live.Session, ask)
		send(reloadDoneMsg{notices: notices, err: err})
	}()
	return nil
}

func (m *Model) onReloadDone(msg reloadDoneMsg) tea.Cmd {
	m.reloading = false
	m.tr.Skills = m.b.SkillFiles() // the reload may have changed the skills
	if msg.err != nil {
		return m.print(errStyle.Render("reload: " + m.clean(msg.err.Error())))
	}
	if len(msg.notices) == 0 {
		return m.notice("reloaded")
	}
	return m.notice(msg.notices...)
}

func (m *Model) cmdHelp(string) tea.Cmd {

	return m.notice(strings.Split(helpText, "\n")...)
}

// cmdName sets the session title, or with no argument shows it. The
// session-log append runs in a Cmd (see setModel: posting the forwarded
// event from inside Update would hang the program).
func (m *Model) cmdName(title string) tea.Cmd {
	if title == "" {
		if t := m.live.Session.Title(); t != "" {
			return m.notice("title: " + t)
		}
		return m.notice("no title; /name <title> sets one")
	}
	live := m.live
	return tea.Batch(
		func() tea.Msg {
			if err := live.Session.SetTitle(title); err != nil {
				return noticeMsg{"event log error: " + m.clean(err.Error())}
			}
			return nil
		},
		m.notice("session named "+m.clean(title)),
	)
}

func (m *Model) cmdThinking(string) tea.Cmd {
	m.tr.ShowThinking = !m.tr.ShowThinking
	if m.tr.ShowThinking {
		return m.notice("thinking shown")
	}
	return m.notice("thinking hidden")
}

func (m *Model) cmdApprove(arg string) tea.Cmd {
	if arg == "" {
		return m.notice(fmt.Sprintf("approval level %s · never | shell | mutating", m.gate.Level()))
	}
	level, err := core.ParseLevel(arg)
	if err != nil {
		return m.print(errStyle.Render(m.clean(err.Error())))
	}
	m.gate.SetLevel(level)
	return m.notice("approval level " + level.String())
}

func (m *Model) cmdAllowed(string) tea.Cmd {
	grants := m.gate.Grants().List()
	if len(grants) == 0 {
		return m.notice("no always grants")
	}
	items := make([]pickItem, len(grants))
	for i, g := range grants {
		items[i] = pickItem{label: m.clean(g), value: g}
	}
	m.openPicker("remove always grant", items, func(g string) tea.Cmd {
		if !m.gate.Grants().Remove(g) {
			return nil // a /resume emptied the grants meanwhile
		}
		return m.notice("removed " + g)
	})
	return nil
}

// cmdMemory prints the backend's memory report.
func (m *Model) cmdMemory(string) tea.Cmd {
	return m.notice(strings.Split(m.b.MemoryReport(), "\n")...)
}

func (m *Model) cmdSession(string) tea.Cmd {
	pct := 0
	if m.window > 0 {
		pct = m.usage.prompt * 100 / m.window
	}
	return m.notice(m.live.Path,
		fmt.Sprintf("in %d · out %d tokens", m.usage.in, m.usage.out),
		fmt.Sprintf("%d%% of %d", pct, m.window))
}

func (m *Model) cmdCopy(string) tea.Cmd {
	if m.reply == "" {
		return m.notice("nothing to copy")
	}
	s := m.o.Redact(m.reply)
	return tea.Batch(tea.SetClipboard(s),
		m.notice(fmt.Sprintf("copied %d chars (via OSC 52, if your terminal supports it)", utf8.RuneCountInString(s))))
}

func (m *Model) cmdResume(string) tea.Cmd {
	infos, err := m.b.Sessions(m.live.Path)
	if err != nil {
		return m.print(errStyle.Render("list sessions: " + m.clean(err.Error())))
	}
	if len(infos) == 0 {
		return m.notice("no other saved session in this project")
	}
	items := make([]pickItem, len(infos))
	for i, in := range infos {
		label := in.FirstMessage
		if in.Title != "" {
			label = in.Title
		}
		items[i] = pickItem{label: m.clean(in.Started.Local().Format(timeLayout) + " " + label), value: in.Path}
	}
	m.openPicker("resume", items, func(path string) tea.Cmd {
		return m.confirmStopTasks("resume another session", func() tea.Cmd { return m.resumeSession(path) })
	})
	return nil
}

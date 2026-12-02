package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/jasonli0226/jas-agent/core"
)

const (
	defaultWidth   = 80
	inputMaxHeight = 10 // visible rows; a taller draft scrolls
	// inputMaxContent caps the draft in visual rows (the textarea's own
	// line limit). Without it the textarea treats MaxHeight as the content
	// cap and newlines stop at 10 lines (#177).
	inputMaxContent = 10000
)

// Options configures the chat.
type Options struct {
	Level    core.Level
	Model    string
	Root     string // project folder shown in the status line
	Windows  bool
	Continue bool   // resume the newest session for this project at start
	Name     string // title for the first session (--name); "" leaves it as is
	Version  string // build version, shown once in the start banner
	Now      func() time.Time
	Redact   func(string) string // masks secrets in text the chat prints; nil is identity
	Hints    bool                // show one-time tips that teach a command when it would help
	WebTools bool                // web_fetch/web_search are on (no link hint)
}

// Model is the inline chat: a transcript printed into scrollback above a live
// region holding the partial reply, queued steering, the input and a status line.
type Model struct {
	b    Backend
	o    Options
	send func(tea.Msg) // posts messages from other goroutines into Update
	out  io.Writer     // the program's output; nil in tests that don't need it
	gate *Gate         // one per chat, so grants outlive /new

	tr    Transcript
	input textarea.Model
	width int

	live      *Live
	closer    *sessionCloser // closes live
	opening   *pendingOpen   // the session being opened, until sessionMsg
	gen       int            // generation of live; output tagged otherwise is dropped
	lastGen   int            // the newest generation handed out
	model     string         // used by /new; follows /model and /resume
	window    int
	branch    string // git branch of the root, refreshed per session and run
	profile   string // active profile, cached: the backend is off limits during a switch
	usage     usage
	run       *activeRun
	reloading bool            // /reload or /profile switch in progress (trust ask may be open)
	frame     int             // loader frame while a run is active
	tickPend  bool            // a loader tick timer is armed
	queued    []string        // steering sent during the current run
	followUps []string        // Ctrl+Q texts sent as the next message once the run ends ok
	hinted    map[string]bool // hints already shown this chat
	denials   int             // tool calls denied in a row, for the reason hint
	approval  *approvalMsg    // the open approval prompt
	// approvalPending holds approval prompts waiting to open: researcher
	// prompts oldest first, behind any main-session prompt at the front.
	approvalPending []approvalMsg
	// lastKey is when the owner last pressed a key or pasted (o.Now): a
	// researcher's prompt waits until they pause (researcherPromptIdle).
	lastKey time.Time
	// deliver is the open delivery offer (a parked prompt asking to send
	// finished task results to the agent); deliveryPending holds offers
	// waiting for the same idle-and-empty gate; autoDeliver marks an auto
	// run armed by auto_continue_tasks: auto, which fires from the parked
	// tick with no prompt.
	deliver         *deliverMsg
	deliveryPending []deliverMsg
	autoDeliver     bool
	// parkTickPend is set while a re-check of the parked prompts is armed.
	parkTickPend bool
	// after arms a timer (tea.Tick; tests record it instead).
	after  func(time.Duration, func(time.Time) tea.Msg) tea.Cmd
	picker *picker // the open picker, shown in place of the input
	onPick func(value string) tea.Cmd
	// onPickCancel runs when the open picker is cancelled (Esc); nil: nothing.
	onPickCancel func() tea.Cmd

	stash      *inputStash // the input set aside while a prompt has it
	ask        *askMsg     // the open question
	askPending []askMsg    // questions waiting for the input
	screen     []string    // every block emitted to the screen (test hook)
	reply      string      // the last final reply, for /copy
	bang       *bangRun    // the owner's running ! command
	bangNotes  []string    // ! command outputs the agent has not seen, for the next message
	checking   *checkRun   // the scenario check while it runs
	fixTurn    bool        // the running turn answers an auto-sent check failure

	slashFor    string // input text the / menu cursor belongs to
	slashCursor int
	slashHidden string // input text at which Esc dismissed the / menu
	hist        history
	pastes      pastes // large pastes collapsed to markers in the input
	err         error  // fatal error returned by Run

	lastCtrlC time.Time
	hint      string // replaces the status line until the next key
	quitting  bool
	closing   bool // Live.Close is running
	closed    bool

	lastTool      ToolOutput // most recent tool_result, for Ctrl+O
	toolExpand    bool       // live-region full-output panel open
	toolExpandOff int        // scroll offset into lastTool.Output
	height        int        // terminal rows; used to cap the expand panel

	printed  []string // every block handed to tea.Println, in order
	outbox   []string // blocks waiting for the in-flight print to finish
	inflight []string // blocks of the in-flight print, until printedMsg
	printing bool
}

// usage is the token use seen in this chat's runs on the current session.
type usage struct {
	prompt  int // prompt tokens of the last request
	in, out int // totals
}

// Messages the model posts to itself.
type (
	printedMsg struct{}
	closedMsg  struct{ err error }
)

// New returns the chat model for b.
func New(b Backend, o Options) *Model {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Redact == nil {
		o.Redact = func(s string) string { return s }
	}
	in := textarea.New()
	in.Prompt = "› "
	in.ShowLineNumbers = false
	in.DynamicHeight = true
	in.MinHeight = 1
	in.MaxHeight = inputMaxHeight
	in.MaxContentHeight = inputMaxContent
	in.SetHeight(1)
	// Enter submits; Alt/Shift+Enter and Ctrl+J (portable LF) insert a newline.
	// On native Windows, onKey also rewrites plain Enter to shift+enter when
	// GetAsyncKeyState says Shift is held (terminals that drop the modifier).
	in.KeyMap.InsertNewline = key.NewBinding(key.WithKeys("alt+enter", "shift+enter", "ctrl+j"))
	st := textarea.DefaultDarkStyles()
	st.Cursor.Blink = false
	st.Focused.CursorLine = lipgloss.NewStyle()
	in.SetStyles(st)
	in.SetWidth(defaultWidth)
	in.Focus()
	m := &Model{
		b: b, o: o, profile: b.Profile(), input: in, width: defaultWidth, model: o.Model,
		tr: Transcript{Width: defaultWidth, Skills: b.SkillFiles()}, after: tea.Tick,
	}
	// send is set after New (Run needs the program first), so read it late.
	m.gate = NewGate(o.Level, o.Windows, o.Redact, func(msg tea.Msg) { m.send(msg) })
	return m
}

// Run runs the chat on in/out until the user quits or ctx ends.
func Run(ctx context.Context, b Backend, o Options, in io.Reader, out io.Writer) error {
	m := New(b, o)
	p := tea.NewProgram(m, tea.WithContext(ctx), tea.WithInput(in), tea.WithOutput(out))
	m.send, m.out = p.Send, out
	_, err := p.Run()
	return errors.Join(m.err, err, m.shutdown())
}

// Init opens the first session, after the start banner — a resumed
// session (Continue) skips the banner.
func (m *Model) Init() tea.Cmd {
	if m.o.Continue {
		return m.openFirst()
	}
	return tea.Batch(m.openFirst(), m.print(m.banner()...))
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		m.tr.Width = msg.Width
		m.input.SetWidth(msg.Width)
	case tea.KeyPressMsg:
		return m, m.onKey(msg)
	case tea.PasteMsg:
		m.lastKey = m.o.Now()
		if !m.quitting && m.picker == nil {
			return m, m.onPaste(msg)
		}
	case hintMsg:
		m.tip(msg.id, msg.text)
		return m, nil
	case sessionMsg:
		return m, m.onSession(msg)
	case textMsg:
		if msg.gen == m.gen {
			return m, m.print(m.tr.Text(msg.s, m.o.Now())...)
		}
	case reasoningMsg:
		if msg.gen == m.gen {
			return m, m.print(m.tr.Reasoning(msg.s, m.o.Now())...)
		}
	case eventMsg:
		if msg.gen == m.gen {
			return m, m.onEvent(msg)
		}
	case runDoneMsg:
		if msg.gen == m.gen {
			return m, m.onRunDone(msg)
		}
	case compactDoneMsg:
		if msg.gen == m.gen {
			return m, m.onCompactDone(msg)
		}
	case reloadDoneMsg:
		return m, m.onReloadDone(msg)
	case newContextMsg:
		return m, m.onNewContext(msg)
	case profileDoneMsg:
		return m, m.onProfileDone(msg)
	case tickMsg:
		return m, m.onTick()
	case parkedTickMsg:
		return m, m.onParkedTick()
	case approvalMsg:
		return m, m.onApproval(msg)
	case approvalGoneMsg:
		return m, m.onApprovalGone(msg)
	case askMsg:
		return m, m.onAsk(msg)
	case taskStartedMsg:
		return m, m.onTaskStarted(msg)
	case bangDoneMsg:
		return m, m.onBangDone(msg)
	case checkDoneMsg:
		return m, m.onCheckDone(msg)
	case noticeMsg:
		return m, m.print(m.tr.Notice(dimStyle.Render(msg.s))...)
	case printedMsg:
		m.printing, m.inflight = false, nil
		return m, m.flush()
	case closedMsg:
		return m, m.onClosed(msg)
	}
	return m, nil
}

// View implements tea.Model.
func (m *Model) View() tea.View {
	var parts []string
	if live := m.tr.Live(); live != "" {
		parts = append(parts, live)
	}
	if panel := m.toolExpandView(); panel != "" {
		parts = append(parts, panel)
	}
	// A blank line keeps the input apart from the agent text above it.
	parts = append(parts, "")
	for _, q := range m.queued {
		line := "↳ " + strings.Join(strings.Fields(q), " ")
		parts = append(parts, dimStyle.Render(ansi.Truncate(line, m.width, "…")))
	}
	for _, q := range m.followUps {
		line := "↳ after run: " + strings.Join(strings.Fields(q), " ")
		parts = append(parts, dimStyle.Render(ansi.Truncate(line, m.width, "…")))
	}
	if l := m.bangLine(); l != "" {
		parts = append(parts, l)
	}
	if l := m.checkLine(); l != "" {
		parts = append(parts, l)
	}
	if l := m.loader(); l != "" {
		parts = append(parts, l)
	}
	if p := m.prompt(); p != "" {
		parts = append(parts, p)
	}
	parts = append(parts, m.rule())
	if m.picker != nil {
		parts = append(parts, m.picker.view(m.width))
	} else {
		parts = append(parts, m.input.View())
		if menu := m.slashMenu(); menu != nil && len(menu.visible()) > 0 {
			parts = append(parts, menu.rows(m.width))
		}
	}
	parts = append(parts, m.rule(), m.statusLine())
	frame := strings.Join(parts, "\n")
	if pending := m.pendingView(strings.Count(frame, "\n") + 1); pending != "" {
		frame = pending + "\n" + frame
	}
	// The zero KeyboardEnhancements still requests basic key disambiguation
	// (Bubble Tea always sets that flag): Kitty keyboard + modifyOtherKeys=2
	// report Shift+Enter where the terminal supports them. Windows Terminal
	// (pre-Kitty) still needs the GetAsyncKeyState fallback in onKey.
	return tea.NewView(frame)
}

// pendingView renders the blocks not yet in scrollback, which stay on
// screen above the live region so a finished block never blinks out
// between leaving Live and its Println. Only the last lines that fit above
// the rest of the frame (below rows tall) show: a resumed transcript is
// hundreds of lines, and a frame taller than the terminal is left to
// Bubble Tea to trim (#272). All of it still goes to scrollback.
func (m *Model) pendingView(below int) string {
	pending := slices.Concat(m.inflight, m.outbox)
	if len(pending) == 0 {
		return ""
	}
	lines := strings.Split(strings.Join(pending, "\n"), "\n")
	if m.height > 0 {
		lines = lines[len(lines)-min(len(lines), max(m.height-below, 0)):]
	}
	return strings.Join(lines, "\n")
}

// prompt is the slot between the queued list and the input where the
// approval prompt renders.
func (m *Model) prompt() string {
	if m.approval != nil {
		return boldStyle.Render(ansi.Wrap(m.approval.prompt, m.width, ""))
	}
	if m.deliver != nil {
		return boldStyle.Render(ansi.Wrap(m.deliveryPrompt(m.deliver.ids), m.width, ""))
	}
	return m.askPrompt()
}

// rule is the dim horizontal line framing the input above and below.
func (m *Model) rule() string {
	return dimStyle.Render(strings.Repeat("─", m.width))
}

func (m *Model) statusLine() string {
	running, waiting := 0, 0
	if m.live != nil && m.live.Tasks != nil {
		running, waiting = m.live.Tasks.Running(), m.live.Tasks.Waiting()
	}
	if m.hint != "" {
		return dimStyle.Render(ansi.Truncate(m.hint, m.width, "…"))
	}
	return statusInfo{
		Profile: m.profile, Model: m.model, Level: m.gate.Level(), Prompt: m.usage.prompt, Window: m.window,
		In: m.usage.in, Out: m.usage.out, Root: m.o.Root, Branch: m.branch, Title: m.title(),
		Queued: len(m.queued) + len(m.followUps), Tasks: running, Waiting: waiting, ShowThinking: m.tr.ShowThinking,
	}.Render(m.width)
}

// title is the open session's title, "" before one opens or when unset.
func (m *Model) title() string {
	if m.live == nil {
		return ""
	}
	return m.live.Session.Title()
}

// expandMaxLines caps how many output lines the Ctrl+O panel shows at once.
const expandMaxLines = 20

// toolExpandView is the live-region panel for the latest tool's full output.
func (m *Model) toolExpandView() string {
	if !m.toolExpand {
		return ""
	}
	out := strings.TrimRight(m.lastTool.Output, "\n")
	if m.lastTool.Tool == "" || out == "" {
		return dimStyle.Render("no tool output to expand  (Ctrl+O collapse)")
	}
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		lines[i] = core.Sanitize(line)
	}
	maxLines := expandMaxLines
	if m.height > 0 {
		// Leave room for input, rules, status, loader, and a blank.
		if room := m.height - 8; room > 4 && room < maxLines {
			maxLines = room
		}
	}
	off := m.toolExpandOff
	if off < 0 {
		off = 0
	}
	if off > len(lines)-1 {
		off = max(len(lines)-1, 0)
	}
	end := off + maxLines
	if end > len(lines) {
		end = len(lines)
	}
	shown := lines[off:end]
	var b strings.Builder
	head := fmt.Sprintf("▸ %s %s — full output", core.Sanitize(m.lastTool.Tool), m.lastTool.Subject)
	if len(lines) > maxLines {
		head += fmt.Sprintf("  (%d–%d/%d)", off+1, end, len(lines))
	}
	head += "  (Ctrl+O collapse)"
	b.WriteString(dimStyle.Render(ansi.Truncate(head, m.width, "…")))
	for _, line := range shown {
		b.WriteByte('\n')
		if m.width > 0 {
			line = ansi.Truncate(line, m.width, "…")
		}
		b.WriteString(dimStyle.Render(line))
	}
	return b.String()
}

// noteLastTool copies the transcript's latest tool into the expand source.
func (m *Model) noteLastTool() {
	if info := m.tr.LastTool(); info.Tool != "" {
		m.lastTool = info
		if m.toolExpand {
			m.toolExpandOff = 0
		}
	}
}

// Printed returns every block of the chat's transcript, in order (test hook).
func (m *Model) Printed() []string { return m.printed }

// Screen returns every block handed to tea.Println, in order (test hook).
func (m *Model) Screen() []string { return m.screen }

// print records blocks in the chat's transcript and shows them.
func (m *Model) print(blocks ...string) tea.Cmd {
	m.printed = append(m.printed, blocks...)
	return m.emit(blocks...)
}

// emit queues blocks for scrollback. Commands run concurrently, so only one
// Println is in flight at a time; it acknowledges itself with printedMsg and
// the next batch goes out then, which keeps blocks in order.
func (m *Model) emit(blocks ...string) tea.Cmd {
	m.screen = append(m.screen, blocks...)
	m.outbox = append(m.outbox, blocks...)
	return m.flush()
}

// flush sends the outbox if no print is in flight. Once quitting with
// nothing left to do, it ends the program after the last print.
func (m *Model) flush() tea.Cmd {
	if m.printing {
		return nil
	}
	done := m.quitting && !m.running() && !m.closing
	if len(m.outbox) == 0 {
		if done {
			return tea.Quit
		}
		return nil
	}
	body := strings.Join(m.outbox, "\n")
	if done {
		m.outbox = nil
		return tea.Sequence(tea.Println(body), tea.Quit)
	}
	m.inflight, m.outbox = m.outbox, nil
	m.printing = true
	return tea.Sequence(tea.Println(body), func() tea.Msg { return printedMsg{} })
}

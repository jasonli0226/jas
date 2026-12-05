package tui

import (
	"io"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
)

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
	relief    int    // the window compaction measures against (Budget.EffWindow); 0 = window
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

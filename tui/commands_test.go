package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers"
	"github.com/jasonli0226/jas-agent/providers/fake"
)

func TestParseCommand(t *testing.T) {
	for _, tc := range []struct {
		in, name, arg string
		ok            bool
	}{
		{"/model glm", "model", "glm", true},
		{"/skill:review fix it", "skill:review", "fix it", true},
		{"/new", "new", "", true},
		{"/skill:review\nfix\nit", "skill:review", "fix\nit", true},
		{"/", "", "", false},
		{"model", "", "", false},
	} {
		name, arg, ok := parseCommand(tc.in)
		assert.Eq(t, name, tc.name)
		assert.Eq(t, arg, tc.arg)
		assert.Eq(t, ok, tc.ok)
	}
}

func TestSuggest(t *testing.T) {
	known := []string{"allowed", "approve", "copy", "help", "model", "new", "quit", "resume", "session", "thinking"}
	assert.Eq(t, suggest("modle", known), "model")
	assert.Eq(t, suggest("res", known), "resume")
	assert.Eq(t, suggest("zzz", known), "")
	assert.Eq(t, suggest("a", known), "allowed") // tie goes alphabetical
	assert.Eq(t, suggest("", known), "")
}

func (c *testChat) printedText() string { return strings.Join(plain(c.m.Printed()), "\n") }

func TestChat_UnknownCommandKeepsInput(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	c.submit("/modle")
	assert.Contains(t, c.printedText(), "unknown command /modle — did you mean /model?")
	assert.Eq(t, c.m.input.Value(), "/modle")
	assert.Eq(t, len(b.prov.Requests), 0)
	assert.Eq(t, c.m.running(), false)
}

// grantShell runs a turn whose shell call is answered "always".
func (c *testChat) grantShell() {
	c.t.Helper()
	c.submit("go")
	c.pumpUntilApproval()
	c.submit("always")
	c.pump()
}

func TestChat_NewKeepsGrantsAndModel(t *testing.T) {
	b := newTestBackend(t, shellTurn("echo hi"), fake.Turn{Text: "ok"})
	c := newTestChatOpts(t, b, Options{Level: core.ShellOnly})
	c.grantShell()
	c.submit("/model other")
	assert.Eq(t, c.m.live.Model, "other")
	c.submit("/approve mutating")
	c.submit("/thinking")
	oldID := c.m.live.ID
	c.newSession()
	assert.Eq(t, c.m.input.Value(), "")
	assert.Eq(t, c.m.live.ID != oldID, true)
	assert.Eq(t, c.m.live.Model, "other")
	assert.Eq(t, b.closes.Load(), 1)
	eqStrings(t, c.m.gate.Grants().List(), []string{"shell: echo hi"})
	assert.Eq(t, c.m.gate.Level(), core.AllMutating)
	assert.Eq(t, c.m.tr.ShowThinking, true)
	assert.Contains(t, c.view(), "other · mutating")
}

func TestChat_ResumeResetsGrants(t *testing.T) {
	b := newTestBackend(t, shellTurn("echo hi"), fake.Turn{Text: "ok"})
	c := newTestChatOpts(t, b, Options{Level: core.ShellOnly})
	c.grantShell()
	first := c.m.live
	c.newSession()
	c.submit("/approve mutating")
	c.submit("/resume")
	assert.Contains(t, c.view(), " go") // the first session's first message
	c.key("enter")
	assert.Eq(t, c.m.live.Path, first.Path)
	assert.Eq(t, len(c.m.gate.Grants().List()), 0)
	assert.Eq(t, c.m.gate.Level(), core.ShellOnly)
	assert.Eq(t, b.closes.Load(), 2)
	assert.Contains(t, c.printedText(), "resumed "+first.ID+" · 4 messages")
}

func TestChat_ResumeLockedKeepsSession(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "ok"})
	other := newTestChat(t, b)
	other.submit("hi")
	other.pump() // still open, so its log is locked
	c := newTestChat(t, b)
	cur := c.m.live
	c.submit("/resume")
	c.key("enter")
	assert.Eq(t, c.m.live, cur)
	assert.Contains(t, c.printedText(), "open in another jas process")
	assert.Eq(t, c.quit, false)
}

func TestChat_IdleOnlyCommandsRefusedWhileRunning(t *testing.T) {
	for _, cmd := range []string{"/new", "/model other", "/resume", "/name t", "/compact", "/reload"} {
		t.Run(cmd, func(t *testing.T) {
			b := newTestBackend(t, fake.Turn{Block: true})
			c := newTestChat(t, b)
			id, model := c.m.live.ID, c.m.live.Model
			c.submit("go")
			c.submit(cmd)
			assert.Contains(t, c.printedText(), "wait for the reply or press Esc first")
			assert.Eq(t, c.m.live.ID, id)
			assert.Eq(t, c.m.live.Model, model)
			assert.Eq(t, c.m.picker == nil, true)
			assert.Eq(t, len(c.m.queued), 0)
		})
	}
}

func TestChat_SkillCommandSendsPrompt(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "done"})
	c := newTestChat(t, b)
	c.submit("/skill:review fix it")
	c.pump()
	want, _ := b.SkillPrompt("review", "fix it")
	msgs := b.prov.Requests[0].Messages
	last := msgs[len(msgs)-1]
	assert.Eq(t, last.Content[0].Text, want)
	printed := plain(c.printedNoBanner())
	assert.Eq(t, printed[0], "◆ skill review")
	assert.Eq(t, printed[1], "› /skill:review fix it")
}

func TestChat_UnknownSkillIsUnknownCommand(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	c.submit("/skill:reviw x")
	assert.Contains(t, c.printedText(), "unknown command /skill:reviw — did you mean /skill:review?")
	assert.Eq(t, len(b.prov.Requests), 0)
}

func TestChat_ModelPicker(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.submit("/model")
	assert.Contains(t, c.view(), "m2")
	c.typeText("2")
	c.key("enter")
	assert.Eq(t, c.m.live.Model, "m2")
	assert.Eq(t, c.m.picker == nil, true)
}

// A model on another provider needs a new session: the provider and its
// key are wired at session start, so switching a live session across
// providers is refused instead of sending the new id to the old endpoint.
func TestChat_ModelSwitchAcrossProvidersRefused(t *testing.T) {
	b := newTestBackend(t)
	b.provider = "vllm"
	c := newTestChat(t, b)
	c.m.live.Provider = "openrouter"
	c.submit("/model m2")
	assert.Contains(t, c.printedText(), "runs on vllm")
	assert.Eq(t, c.m.live.Model, "m")
	before, err := os.ReadFile(c.m.live.Path)
	assert.NoErr(t, err)
	assert.NotContains(t, string(before), "model_changed")
}

// Ctrl+S in the /model picker also stores the choice as the config default.
func TestChat_ModelPickerCtrlSSetsDefault(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	c.submit("/model")
	c.typeText("2")
	c.key("ctrl+s")
	assert.Eq(t, c.m.live.Model, "m2")
	assert.Eq(t, strings.Join(b.defaults, ","), "m2")
	assert.Contains(t, c.printedText(), "default model m2")
	assert.Eq(t, c.m.picker == nil, true)
}

// Ctrl+S refuses a cross-provider default for the same reason Enter does:
// the default would send the new model's id to the old endpoint.
func TestChat_ModelDefaultAcrossProvidersRefused(t *testing.T) {
	b := newTestBackend(t)
	b.provider = "vllm"
	c := newTestChat(t, b)
	c.m.live.Provider = "openrouter"
	c.submit("/model")
	c.typeText("2")
	c.key("ctrl+s")
	assert.Eq(t, len(b.defaults), 0)
	assert.Contains(t, c.printedText(), "runs on vllm")
}

// Regression: /model with a qualified reference ("openrouter/m2") sent
// the whole reference as the model id — the provider answered 400 for
// "openrouter/m2 is not a valid model ID". The switch must store the bare id.
func TestChat_ModelSwitchStripsProviderPrefix(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "ok"})
	b.provider = "openrouter"
	c := newTestChat(t, b)
	c.submit("/model openrouter/m2")
	assert.Eq(t, c.m.live.Model, "m2")
	c.submit("go")
	c.pump()
	assert.Eq(t, b.prov.Requests[0].Model, "m2")
	assert.Contains(t, c.printedText(), "model openrouter/m2")
}

// Regression: /model logged model_changed synchronously inside Update. The
// log forwards every event to the chat's own message queue, and posting
// there from Update blocks forever on the program's unbuffered Send — the
// UI hung when Enter chose a model. The append must run in a Cmd instead.
func TestChat_ModelSwitchLogsFromCmd(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("/model m2")
	_, cmd := c.m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	before, err := os.ReadFile(c.m.live.Path)
	assert.NoErr(t, err)
	assert.NotContains(t, string(before), "model_changed") // not logged in Update
	c.run(cmd)
	after, err := os.ReadFile(c.m.live.Path)
	assert.NoErr(t, err)
	assert.Contains(t, string(after), "model_changed") // logged by the Cmd
	assert.Contains(t, c.printedText(), "model m2")
	assert.Eq(t, c.m.live.Model, "m2")
}

func TestChat_ThinkingApproveSessionCopy(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "the reply"})
	c := newTestChat(t, b)
	c.submit("/copy")
	assert.Contains(t, c.printedText(), "nothing to copy")
	c.submit("/thinking")
	c.submit("/thinking")
	c.submit("/approve")
	c.submit("/approve shell")
	c.submit("/approve bogus")
	assert.Eq(t, c.m.gate.Level(), core.ShellOnly)
	c.submit("hi")
	c.pump()
	c.submit("/copy")
	c.submit("/session")
	out := c.printedText()
	for _, s := range []string{"thinking shown", "thinking hidden", "never | shell | mutating",
		"invalid approve level", "copied 9 chars (via OSC 52, if your terminal supports it)", c.m.live.Path, "% of 100000"} {
		assert.Contains(t, out, s)
	}
}

func TestChat_AllowedRemovesGrant(t *testing.T) {
	b := newTestBackend(t, shellTurn("echo hi"), fake.Turn{Text: "ok"})
	c := newTestChatOpts(t, b, Options{Level: core.ShellOnly})
	c.submit("/allowed")
	assert.Contains(t, c.printedText(), "no always grants")
	c.grantShell()
	c.submit("/allowed")
	c.key("enter")
	assert.Contains(t, c.printedText(), "removed shell: echo hi")
	assert.Eq(t, len(c.m.gate.Grants().List()), 0)
}

func TestChat_RedactsNotices(t *testing.T) {
	b := newTestBackend(t, shellTurn("echo sk-secret"), fake.Turn{Text: "ok"})
	redact := func(s string) string { return strings.ReplaceAll(s, "sk-secret", "[REDACTED]") }
	b.redact = redact
	c := newTestChatOpts(t, b, Options{Level: core.ShellOnly, Redact: redact})
	c.submit("go")
	c.pumpUntilApproval()
	assert.Contains(t, c.view(), "echo [REDACTED]")
	c.submit("always")
	c.pump()
	c.submit("/allowed")
	assert.Contains(t, c.view(), "echo [REDACTED]")
	assert.NotContains(t, c.view()+c.printedText(), "sk-secret")
}

func TestChat_SlashListingAndTab(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("/s")
	v := c.view()
	assert.Contains(t, v, "/session")
	assert.Contains(t, v, "/skill:review")
	assert.NotContains(t, v, "/model")
	c.update(tea.KeyPressMsg{Code: tea.KeyTab})
	assert.Eq(t, c.m.input.Value(), "/session ")
	assert.NotContains(t, c.view(), "/skill:review")
}

func TestChat_SlashMenuShowsDescriptions(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("/")
	v := c.view()
	assert.Contains(t, v, "› /allowed") // the cursor starts on the first row
	assert.Contains(t, v, "/model")
	assert.Contains(t, v, "switch model")
}

// Names starting with what is typed rank above names merely containing it.
func TestChat_SlashMenuPrefixFirstAndUpDown(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("/s")
	v := c.view()
	assert.Eq(t, strings.Index(v, "/session") < strings.Index(v, "/settings"), true)
	assert.Eq(t, strings.Index(v, "/settings") < strings.Index(v, "/skill:review"), true)
	assert.Eq(t, strings.Index(v, "/skill:review") < strings.Index(v, "/resume"), true)
	c.update(tea.KeyPressMsg{Code: tea.KeyDown}) // session → settings
	c.update(tea.KeyPressMsg{Code: tea.KeyDown}) // settings → skill:review
	assert.Contains(t, c.view(), "› /skill:review")
	c.update(tea.KeyPressMsg{Code: tea.KeyEnter}) // a partial name completes
	assert.Eq(t, c.m.input.Value(), "/skill:review ")
	assert.Eq(t, len(c.printedNoBanner()), 0)
}

func TestChat_SlashMenuEscDismissesUntilEdited(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("/s")
	c.update(tea.KeyPressMsg{Code: tea.KeyEscape})
	assert.NotContains(t, c.view(), "/session")
	assert.Eq(t, c.m.input.Value(), "/s")
	c.typeText("e")
	assert.Contains(t, c.view(), "/session")
}

func TestChat_HelpMentionsGrantScope(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.submit("/help")
	assert.Contains(t, c.printedText(), "covers any arguments to the first two words")
}

func TestChat_HelpMentionsClearScreen(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.submit("/help")
	got := c.printedText()
	assert.Contains(t, got, "Ctrl-L clear the screen (keep session)")
	assert.Contains(t, got, "Ctrl-O expand or collapse the latest tool output")
	assert.Contains(t, got, "start a fresh conversation with skills and context reloaded; clears the screen")
}

// pendingNew types /new, lets its rescan return and returns the open
// command without running it.
func (c *testChat) pendingNew() tea.Cmd {
	c.t.Helper()
	c.typeText("/new")
	c.key("enter")
	_, cmd := c.m.Update(c.newContext())
	if cmd == nil {
		c.t.Fatal("no open command")
	}
	return cmd
}

// newContext waits for the newContextMsg /new's rescan posts and returns
// it without feeding it to the model; messages before it are fed.
func (c *testChat) newContext() newContextMsg {
	c.t.Helper()
	timeout := time.After(5 * time.Second)
	for {
		select {
		case msg := <-c.msgs:
			if nc, ok := msg.(newContextMsg); ok {
				return nc
			}
			c.update(msg)
		case <-timeout:
			c.t.Fatal("timed out waiting for /new's rescan")
			return newContextMsg{}
		}
	}
}

// newSession runs /new through its rescan and the open.
func (c *testChat) newSession() {
	c.t.Helper()
	c.submit("/new")
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(newContextMsg); return ok })
}

func TestChat_InputWaitsForNewSession(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	open := c.pendingNew()
	c.submit("hi")
	assert.Eq(t, c.m.input.Value(), "hi")
	assert.Eq(t, c.m.running(), false)
	c.run(open)
	c.key("enter")
	assert.Eq(t, c.m.running(), true)
	c.pump()
}

func TestChat_QuitDuringNewClosesBoth(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	open := c.pendingNew()
	c.key("ctrl+c")
	c.key("ctrl+c")
	assert.Eq(t, c.quit, false) // waits for the open
	c.run(open)
	assert.Eq(t, c.quit, true)
	assert.Eq(t, b.closes.Load(), 2)
	assert.NoErr(t, c.shutdown())
	assert.Eq(t, b.closes.Load(), 2)
}

func TestChat_ShutdownWithNewThatNeverRan(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	open := c.pendingNew()
	assert.NoErr(t, c.shutdown())
	assert.Eq(t, b.closes.Load(), 1)           // the current session
	for _, cmd := range batchCmds(t, open()) { // the late open runs nothing
		cmd()
	}
	assert.Eq(t, b.closes.Load(), 1)
}

func TestChat_ShutdownWithNewWhoseMessageWasLost(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	open := c.pendingNew()
	for _, cmd := range batchCmds(t, open()) { // closes the old session, opens the new one; messages dropped
		cmd()
	}
	assert.NoErr(t, c.shutdown()) // closes the new one
	assert.Eq(t, b.closes.Load(), 2)
}

func TestChat_StaleSessionIsClosed(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	cur := c.m.live
	stale, err := b.NewSession("m", core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	c.update(sessionMsg{gen: c.m.gen + 99, live: stale})
	assert.Eq(t, c.m.live, cur)
	assert.Eq(t, b.closes.Load(), 1)
}

// An approval sets an open picker aside and brings it back after the answer
// (review R1: an approval takes the input, then gives it back).
func TestChat_ApprovalSetsPickerAside(t *testing.T) {
	release := make(chan struct{})
	b := newTestBackend(t, shellTurn("echo hi"), fake.Turn{Text: "ok"},
		fake.Turn{Calls: []fake.Call{{Name: "shell", Args: string(shellArgs("make"))}}, OnEmit: func() { <-release }},
		fake.Turn{Text: "done"})
	c := newTestChatOpts(t, b, Options{Level: core.ShellOnly})
	c.grantShell()
	c.submit("build")
	c.submit("/allowed")
	assert.Eq(t, c.m.picker != nil, true)
	close(release)
	c.pumpUntilApproval()
	assert.Eq(t, c.m.picker == nil, true)
	assert.Contains(t, c.view(), "approve shell: make?")
	c.submit("y")
	var status string
	c.pumpUntil(func(msg tea.Msg) bool {
		ev, ok := msg.(eventMsg)
		if ok && ev.typ == core.EvToolResult {
			status, _ = ev.data["status"].(string)
		}
		return ok && ev.typ == core.EvToolResult
	})
	assert.Eq(t, status, "ok")
	c.pump()
	eqStrings(t, c.m.gate.Grants().List(), []string{"shell: echo hi"})
	assert.Eq(t, c.m.picker != nil, true)
}

// compactBackend is a test backend with a small window (room for the system
// prompt and tool schemas below the auto-compaction trigger) and a Keep small
// enough that three exchanges have something to compact.
func compactBackend(t *testing.T, turns ...fake.Turn) *testBackend {
	b := newTestBackend(t, turns...)
	b.window, b.keep = 2000, 1
	return b
}

func TestChat_CompactCommand(t *testing.T) {
	b := compactBackend(t,
		fake.Turn{Text: "a1"}, fake.Turn{Text: "a2"},
		fake.Turn{Text: "a3", Usage: providers.Usage{PromptTokens: 1200}},
		fake.Turn{Text: "## Goal\nthe summary"})
	c := newTestChat(t, b)
	for _, q := range []string{"q1", "q2", "q3"} {
		c.submit(q)
		c.pump()
	}
	assert.Contains(t, c.view(), " 60% ")
	c.submit("/compact keep the API notes")
	assert.Contains(t, c.printedText(), "compacting…")
	assert.Eq(t, c.m.running(), true)
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(compactDoneMsg); return ok })
	assert.Eq(t, c.m.running(), false)
	assert.Eq(t, len(b.prov.Requests), 4)
	assert.Contains(t, requestText(b.prov.Requests[3]), "Pay special attention to: keep the API notes")
	out := c.printedText()
	assert.Contains(t, out, "compacted 4 messages · ")
	assert.Contains(t, out, " → ")
	assert.NotContains(t, out, "· compacted earlier messages") // the command's own line is enough
	if c.m.usage.prompt >= 1200 {
		t.Fatalf("ctx%% did not drop: prompt %d", c.m.usage.prompt)
	}
	assert.NotContains(t, c.view(), " 60% ")
}

func TestChat_CompactNothingYet(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	c.submit("/compact")
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(compactDoneMsg); return ok })
	assert.Contains(t, c.printedText(), "nothing to compact yet")
	assert.Eq(t, len(b.prov.Requests), 0)
}

func TestChat_CompactRefusedWhileRunning(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Block: true})
	c := newTestChat(t, b)
	c.submit("go")
	c.submit("/compact")
	assert.Contains(t, c.printedText(), "wait for the reply or press Esc first")
	assert.NotContains(t, c.printedText(), "compacting…")
}

func TestChat_CompactEscCancels(t *testing.T) {
	b := compactBackend(t, fake.Turn{Text: "a1"}, fake.Turn{Text: "a2"}, fake.Turn{Block: true})
	c := newTestChat(t, b)
	for _, q := range []string{"q1", "q2"} {
		c.submit(q)
		c.pump()
	}
	c.submit("/compact")
	assert.Eq(t, c.m.running(), true)
	c.key("esc")
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(compactDoneMsg); return ok })
	assert.Eq(t, c.m.running(), false)
	assert.Contains(t, c.printedText(), "compacting…\ninterrupted")
	assert.NotContains(t, c.printedText(), "compaction failed")
	assert.Eq(t, len(c.m.live.Session.Messages()), 4) // history unchanged
}

func TestChat_QuitDuringCompactWaits(t *testing.T) {
	b := compactBackend(t, fake.Turn{Text: "a1"}, fake.Turn{Text: "a2"}, fake.Turn{Block: true})
	c := newTestChat(t, b)
	for _, q := range []string{"q1", "q2"} {
		c.submit(q)
		c.pump()
	}
	c.submit("/compact")
	c.key("ctrl+c")
	c.key("ctrl+c")
	assert.Eq(t, c.quit, false)
	assert.Eq(t, b.closes.Load(), 0)
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(compactDoneMsg); return ok })
	assert.Eq(t, c.quit, true)
	assert.Eq(t, b.closes.Load(), 1)
}

func TestChat_CompactListedAndInHelp(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("/comp")
	assert.Contains(t, c.view(), "/compact")
	c.m.input.Reset()
	c.submit("/help")
	assert.Contains(t, c.printedText(), "/compact [focus]")
}

func TestChat_AutoCompactionPrintsRow(t *testing.T) {
	b := compactBackend(t,
		fake.Turn{Text: "a1", Usage: providers.Usage{PromptTokens: 1200}},
		fake.Turn{Text: "the summary"}, fake.Turn{Text: "a2"})
	c := newTestChat(t, b)
	c.submit("q1")
	c.pump()
	c.submit("q2") // over half the window: compacts before the request
	c.pump()
	assert.Eq(t, len(b.prov.Requests), 3)
	assert.Contains(t, c.printedText(), "· compacted earlier messages (")
	assert.NotContains(t, c.view(), " 60% ")
}

func TestChat_NameCommandSetsAndShowsTitle(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "ok"})
	c := newTestChat(t, b)
	c.submit("/name")
	assert.Contains(t, c.printedText(), "no title; /name <title> sets one")
	c.submit("/name  fix   login ")
	assert.Eq(t, c.m.live.Session.Title(), "fix login")
	assert.Contains(t, c.printedText(), "session named fix login")
	assert.Contains(t, c.view(), "· fix login")
	c.submit("/name")
	assert.Contains(t, c.printedText(), "title: fix login")
}

func TestChat_ResumePickerShowsTitle(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "ok"})
	c := newTestChat(t, b)
	c.submit("go")
	c.pump()
	c.submit("/name login bug")
	c.newSession()
	c.submit("/resume")
	assert.Contains(t, c.view(), " login bug")
	c.key("enter")
	assert.Eq(t, c.m.live.Session.Title(), "login bug")
}

func TestChat_NameOptionTitlesFirstSession(t *testing.T) {
	c := newTestChatOpts(t, newTestBackend(t), Options{Name: "ci job"})
	assert.Eq(t, c.m.live.Session.Title(), "ci job")
	assert.Contains(t, c.view(), "· ci job")
}

func TestChat_ReloadCommand(t *testing.T) {
	b := newTestBackend(t)
	b.reloadSystem = "after-reload UNIQUE-88"
	c := newTestChat(t, b)
	before := c.m.live.Session.System()
	c.submit("/reload")
	c.pumpAsk()
	assert.Eq(t, c.m.reloading, true)
	if c.m.ask == nil {
		t.Fatal("trust ask not open")
	}
	c.submit("y")
	c.pumpUntil(func(msg tea.Msg) bool { _, ok := msg.(reloadDoneMsg); return ok })
	assert.Eq(t, c.m.reloading, false)
	assert.Eq(t, c.m.live.Session.System(), "after-reload UNIQUE-88")
	if c.m.live.Session.System() == before {
		t.Fatal("system prompt unchanged after /reload")
	}
	assert.Contains(t, c.printedText(), "reloaded · AGENTS.md loaded")
	assert.Eq(t, len(b.reloadAsk), 1)
	assert.Eq(t, b.reloadAsk[0], "y") // the answer the chat gave the trust ask
}

func TestChat_ReloadRefusedWhileRunning(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Block: true})
	c := newTestChat(t, b)
	c.submit("go")
	c.submit("/reload")
	assert.Contains(t, c.printedText(), "wait for the reply or press Esc first")
	assert.Eq(t, c.m.reloading, false)
}

func TestChat_ReloadListedAndInHelp(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.typeText("/rel")
	assert.Contains(t, c.view(), "/reload")
	c.m.input.Reset()
	c.submit("/help")
	assert.Contains(t, c.printedText(), "/reload")
	assert.Contains(t, c.printedText(), "reload AGENTS.md, skills and project context")
}

func TestChat_SettingsListSetUnset(t *testing.T) {
	b := newTestBackend(t)
	b.settings = map[string]SettingLine{
		"model":   {Key: "model", Value: "m", Source: "global config"},
		"approve": {Key: "approve", Value: "never", Source: "default", Options: []string{"never", "shell", "mutating"}},
	}
	c := newTestChat(t, b)
	c.submit("/settings")
	assert.Eq(t, c.m.picker != nil, true)
	assert.Contains(t, c.view(), "approve")
	assert.Contains(t, c.view(), "never (default)")
	c.key("esc")
	assert.Eq(t, c.m.picker == nil, true)

	c.submit("/settings model")
	assert.Contains(t, c.printedText(), "global config")
	c.submit("/settings approve shell")
	assert.Contains(t, c.printedText(), "approve=shell (local config)")
	assert.Eq(t, b.setCalls[len(b.setCalls)-1], "local approve=shell")
	assert.Eq(t, c.m.gate.Level(), core.ShellOnly)
	c.submit("/settings --project model other")
	assert.Eq(t, b.setCalls[len(b.setCalls)-1], "project model=other")
	c.submit("/settings unset approve")
	assert.Eq(t, b.setCalls[len(b.setCalls)-1], "unset local approve")
	c.submit("/settings --global unset model")
	assert.Eq(t, b.setCalls[len(b.setCalls)-1], "unset global model")
}

// /settings model switches the live session like /model, not only the
// config file: the next request goes out on the new model.
func TestChat_SettingsModelSwitchesLiveSession(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.submit("/settings model m2")
	assert.Eq(t, c.m.live.Model, "m2")
	assert.Eq(t, c.m.model, "m2")
	log, err := os.ReadFile(c.m.live.Path)
	assert.NoErr(t, err)
	assert.Contains(t, string(log), "model_changed")
}

// A /settings model on another provider keeps the live session on its
// model (the provider is wired at start) but /new opens on the new one.
func TestChat_SettingsModelAcrossProvidersWaitsForNew(t *testing.T) {
	b := newTestBackend(t)
	b.provider = "vllm"
	c := newTestChat(t, b)
	c.m.live.Provider = "openrouter"
	c.submit("/settings model m2")
	assert.Contains(t, c.printedText(), "runs on vllm")
	assert.Eq(t, c.m.live.Model, "m")
	assert.Eq(t, c.m.model, "m2")
}

func TestChat_SettingsHintsAndFarmBellApplyLive(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.m.o.Hints, c.m.o.FarmBell = true, true
	c.submit("/settings hints false")
	c.submit("/settings farm_bell false")
	assert.Eq(t, c.m.o.Hints, false)
	assert.Eq(t, c.m.o.FarmBell, false)
	assert.NotContains(t, c.printedText(), "takes effect on /new")
}

// Keys read when a session starts say so instead of silently waiting.
func TestChat_SettingsSessionStartKeyNamesNew(t *testing.T) {
	c := newTestChat(t, newTestBackend(t))
	c.submit("/settings max_turns 5")
	assert.Contains(t, c.printedText(), "max_turns takes effect on /new")
}

func TestChat_SettingsPickerEnumSet(t *testing.T) {
	b := newTestBackend(t)
	b.settings = map[string]SettingLine{
		"approve": {Key: "approve", Value: "never", Source: "default", Options: []string{"never", "shell", "mutating"}},
		"model":   {Key: "model", Value: "m", Source: "global config"},
	}
	c := newTestChat(t, b)
	c.submit("/settings")
	assert.Eq(t, c.m.picker != nil, true)
	c.typeText("approve")
	c.key("enter")
	assert.Eq(t, c.m.picker != nil, true)
	assert.Contains(t, c.view(), "shell")
	c.typeText("shell")
	c.key("enter")
	assert.Eq(t, c.m.picker == nil, true)
	assert.Eq(t, b.setCalls[len(b.setCalls)-1], "local approve=shell")
	assert.Eq(t, c.m.gate.Level(), core.ShellOnly)
	assert.Contains(t, c.printedText(), "approve=shell (local config)")
}

func TestChat_SettingsPickerEscCancels(t *testing.T) {
	b := newTestBackend(t)
	b.settings = map[string]SettingLine{
		"approve": {Key: "approve", Value: "never", Source: "default", Options: []string{"never", "shell", "mutating"}},
	}
	c := newTestChat(t, b)
	c.submit("/settings")
	c.key("esc")
	assert.Eq(t, c.m.picker == nil, true)
	assert.Eq(t, len(b.setCalls), 0)

	c.submit("/settings")
	c.typeText("approve")
	c.key("enter")
	assert.Eq(t, c.m.picker != nil, true)
	c.key("esc")
	assert.Eq(t, c.m.picker == nil, true)
	assert.Eq(t, len(b.setCalls), 0)
}

func TestChat_SettingsPickerFreeTextPrefills(t *testing.T) {
	b := newTestBackend(t)
	b.settings = map[string]SettingLine{
		"model": {Key: "model", Value: "m", Source: "global config"},
	}
	c := newTestChat(t, b)
	c.submit("/settings")
	c.typeText("model")
	c.key("enter")
	assert.Eq(t, c.m.picker == nil, true)
	assert.Eq(t, c.m.input.Value(), "/settings model ")
	assert.Eq(t, len(b.setCalls), 0)
}

func TestTakeSettingsScope(t *testing.T) {
	scope, rest := takeSettingsScope("--local approve shell")
	assert.Eq(t, scope, "local")
	assert.Eq(t, strings.Join(rest, " "), "approve shell")
	scope, rest = takeSettingsScope("unset --project model")
	assert.Eq(t, scope, "project")
	assert.Eq(t, strings.Join(rest, " "), "unset model")
	scope, rest = takeSettingsScope("--in-profile approve shell")
	assert.Eq(t, scope, "profile")
	assert.Eq(t, strings.Join(rest, " "), "approve shell")
}

func TestCmdSettings_InProfile(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	c.submit("/settings --in-profile approve shell")
	assert.Eq(t, b.setCalls[len(b.setCalls)-1], "profile approve=shell")
	assert.Contains(t, c.printedText(), "approve=shell (profile config)")
	assert.Eq(t, c.m.gate.Level(), core.ShellOnly)
	c.submit("/settings unset --in-profile approve")
	assert.Eq(t, b.setCalls[len(b.setCalls)-1], "unset profile approve")
	assert.Contains(t, c.printedText(), "unset approve from profile config")
}

func TestCmdSettings_InProfileNamesParent(t *testing.T) {
	b := newTestBackend(t)
	b.inheritedKey = "approve"
	c := newTestChat(t, b)
	c.submit("/settings --in-profile approve shell")
	assert.Contains(t, c.printedText(), "approve=shell (profile config) (overrides profile base)")
	c.submit("/settings unset --in-profile approve")
	assert.Contains(t, c.printedText(), "unset approve from profile config (now inherited from profile base)")
}

func TestCmdSettings_RefusedWhileSwitching(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	c.m.reloading = true
	for _, cmd := range []string{"/settings", "/settings approve shell", "/settings model", "/settings unset approve"} {
		c.m.input.Reset()
		before := len(c.printedText())
		c.submit(cmd)
		assert.Contains(t, c.printedText()[before:], waitNotice)
	}
	assert.Eq(t, len(b.setCalls), 0)
	assert.Eq(t, c.m.picker == nil, true)
	assert.Eq(t, idleOnly["settings"], false) // still allowed during a run
}

func TestSkillCommand_RefusedWhileSwitchingBeforeBackend(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	c.m.reloading = true
	c.submit("/skill:review x")
	assert.Contains(t, c.printedText(), waitNotice)
	assert.Eq(t, b.skillPrompts, 0)
}

func TestCommand_Memory(t *testing.T) {
	b := newTestBackend(t)
	b.memoryReport = "memory: on\nprofile: /m/p"
	c := newTestChat(t, b)
	c.submit("/memory")
	assert.Contains(t, c.printedText(), "memory: on")
	assert.Contains(t, c.printedText(), "profile: /m/p")
	assert.Eq(t, commandDesc["memory"], "show memory dirs and index size")
	assert.Eq(t, idleOnly["memory"], false)
}

func TestCheck_NoScenario(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChat(t, b)
	c.submit("/check")
	assert.Contains(t, c.printedText(), "no check: add check: to .jas/scenario.yaml")
	assert.Eq(t, b.checkCalls.Load(), 1)
	assert.Eq(t, c.m.ask == nil, true)
}

func TestCheck_Pass(t *testing.T) {
	b := newTestBackend(t)
	b.check = &CheckOutcome{Cmd: "go test ./...", Duration: 2 * time.Second}
	c := newTestChat(t, b)
	c.submit("/check")
	assert.Contains(t, c.printedText(), "check passed: go test ./... (2s)")
	assert.Eq(t, c.m.ask == nil, true)
	assert.Eq(t, len(b.prov.Requests), 0)
}

func TestCheck_Fail(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "fixed"})
	b.check = &CheckOutcome{Cmd: "go test ./...", ExitCode: 1, Tail: "FAIL x_test.go:3"}
	c := newTestChat(t, b)
	c.typeText("/check")
	_, cmd := c.m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("/check returned no command")
	}
	assert.Eq(t, b.checkCalls.Load(), 0) // the check runs in the command, not in Update
	c.run(cmd)
	assert.Eq(t, b.checkCalls.Load(), 1)
	assert.Contains(t, c.printedText(), "check failed: go test ./... (exit 1)")
	assert.Eq(t, c.m.lastTool.Output, "FAIL x_test.go:3") // Ctrl-O shows the tail
	if c.m.ask == nil {
		t.Fatal("no send-to-model question")
	}
	assert.Contains(t, ansi.Strip(c.m.askPrompt()), "send the output to the model? [y/N]")
	c.submit("y")
	c.pump()
	assert.Eq(t, len(b.prov.Requests), 1)
	got := requestText(b.prov.Requests[0])
	want := core.CheckFixMessage("go test ./...", core.CheckResult{ExitCode: 1, Output: "FAIL x_test.go:3"}, nil)
	assert.Contains(t, got, want)
	if !strings.HasPrefix(want, "The project check failed:") {
		t.Fatalf("fix message %q", want)
	}
}

func TestCheck_FailDeclined(t *testing.T) {
	b := newTestBackend(t)
	b.check = &CheckOutcome{Cmd: "make test", TimedOut: true, ExitCode: -1}
	c := newTestChat(t, b)
	c.submit("/check")
	assert.Contains(t, c.printedText(), "check failed: make test (timed out)")
	c.submit("")
	assert.Eq(t, c.m.ask == nil, true)
	assert.Eq(t, len(b.prov.Requests), 0)
	assert.Eq(t, c.m.running(), false)
}

func TestCheck_WaitsForRun(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Block: true})
	b.check = &CheckOutcome{Cmd: "go test ./..."}
	c := newTestChat(t, b)
	c.submit("hi")
	c.submit("/check")
	assert.Contains(t, c.printedText(), "wait for the reply or press Esc first")
	assert.Eq(t, b.checkCalls.Load(), 0)
	assert.Eq(t, len(c.m.queued), 0)
}

func TestCheck_InHelpAndMenu(t *testing.T) {
	assert.Contains(t, helpText, "/check ")
	assert.Eq(t, commandDesc["check"], "run the project check")
}

func TestCheck_FailOfferIsQuiet(t *testing.T) {
	b := newTestBackend(t)
	b.check = &CheckOutcome{Cmd: "go test ./...", ExitCode: 1}
	c := newTestChatOpts(t, b, Options{FarmBell: true})
	c.submit("/check")
	if c.m.ask == nil {
		t.Fatal("no send-to-model question")
	}
	assert.Eq(t, c.m.bells, 0)
	c.submit("")
}

func TestCheck_WaitingOfferClaimsNoFarm(t *testing.T) {
	b := newTestBackend(t)
	c := newTestChatOpts(t, b, Options{FarmBell: true})
	c.m.askPending = append(c.m.askPending, farmAskMsg{prompt: checkSendPrompt, quiet: true})
	assert.Eq(t, c.m.askStrip(), "")
	c.m.askPending = append(c.m.askPending, farmAskMsg{prompt: "retry?"})
	assert.Eq(t, c.m.askStrip(), farmNeedsYou)
	c.m.askPending = nil
}

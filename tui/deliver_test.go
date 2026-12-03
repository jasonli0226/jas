package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/tasks"
)

// requestUser is the text of a request's last user message.
func requestUser(t *testing.T, b *testBackend, i int) string {
	t.Helper()
	reqs := b.prov.Requests
	if i >= len(reqs) {
		t.Fatalf("request %d of %d", i, len(reqs))
	}
	var sb strings.Builder
	for _, blk := range reqs[i].Messages[len(reqs[i].Messages)-1].Content {
		sb.WriteString(blk.Text)
	}
	return sb.String()
}

// finishWhileIdle starts a task that ends while the chat is idle: the
// manager holds its result and the finish event has been processed,
// arming delivery. It returns the task's id. It pumps the finish event
// through the bridge.
func finishWhileIdle(c *testChat) int {
	task, err := c.m.live.Tasks.StartShell("echo hi", 0, "owner")
	if err != nil {
		c.t.Fatalf("start task: %v", err)
	}
	id := task.ID
	c.pumpUntil(func(tea.Msg) bool {
		return strings.Contains(c.printedText(), fmt.Sprintf("shell#%d done", id))
	})
	return id
}

// deliverChat is a chat with one held result (task #1, text r1) and mode.
func deliverChat(t *testing.T, mode string) (*testChat, *testBackend) {
	t.Helper()
	b := newTestBackend(t, fake.Turn{Text: "ok"}, fake.Turn{Text: "ok"})
	b.tasks = true
	b.delivery = mode
	b.pending = []core.PendingTask{{ID: 1, Text: heldTaskText}}
	c := newTestChat(t, b)
	return c, b
}

// armedDelivery arms delivery for the held results by simulating the
// session-open re-arm (the resume path).
func armedDelivery(c *testChat) {
	c.run(c.m.armDeliveryHeld())
}

func TestDelivery_AskOpensWhenIdle(t *testing.T) {
	c, b := deliverChat(t, "ask")
	armedDelivery(c)
	if c.m.deliver == nil {
		t.Fatal("delivery prompt did not open on an idle chat")
	}
	assert.Contains(t, ansi.Strip(c.m.prompt()), "task #1 finished — send results to the agent? [y/N]")

	c.submit("y")
	c.pump()
	assert.Eq(t, len(b.prov.Requests), 1)
	text := requestUser(t, b, 0)
	assert.Contains(t, text, "[background task #1 finished")
	assert.Contains(t, text, tasks.UntrustedNote)
	del := taskEvents(t, c.m.live.Path, core.EvTaskDelivered)
	assert.Eq(t, len(del), 1)
	assert.Eq(t, del[0]["via"], any("message"))
}

func TestDelivery_AskNKeepsHeld(t *testing.T) {
	c, b := deliverChat(t, "ask")
	armedDelivery(c)
	c.idle()
	c.submit("n")
	assert.Eq(t, len(b.prov.Requests), 0)
	assert.Eq(t, len(taskEvents(t, c.m.live.Path, core.EvTaskDelivered)), 0)
	assert.Eq(t, len(c.m.live.Tasks.Held()), 1)

	// The held result still rides the next plain message.
	c.submit("hello")
	c.pump()
	assert.Contains(t, requestUser(t, b, 0), "[background task #1 finished")
	assert.Contains(t, requestUser(t, b, 0), "hello")
}

func TestDelivery_AskNOfferReArmsWhileIdle(t *testing.T) {
	// Answering n dismisses the offer but re-arms delivery for the still
	// held results: the next idle moment offers them again rather than
	// leaving them unsent until the next finish or run.
	c, b := deliverChat(t, "ask")
	armedDelivery(c)
	c.idle()
	c.submit("n")
	assert.Eq(t, len(b.prov.Requests), 0)
	assert.Eq(t, len(c.m.live.Tasks.Held()), 1)
	if c.m.deliver != nil {
		t.Fatal("the offer itself must close on n")
	}
	assert.Eq(t, len(c.m.deliveryPending), 1) // parked behind the typing wait
	c.now = c.now.Add(time.Minute)
	c.update(parkedTickMsg{})
	if c.m.deliver == nil {
		t.Fatal("declined results are not re-offered once the owner is idle")
	}
}

func TestDelivery_AskNeverStealsDraft(t *testing.T) {
	c, _ := deliverChat(t, "ask")
	c.typeText("half a thought")
	armedDelivery(c)
	c.update(parkedTickMsg{})
	assert.Eq(t, c.m.input.Value(), "half a thought")
	for range len("half a thought") {
		c.key("backspace")
	}
	c.idle()
	if c.m.deliver == nil {
		t.Fatal("prompt did not open after the draft cleared")
	}
}

func TestDelivery_PlainMessageResolvesPrompt(t *testing.T) {
	// Parked offer: a draft in the box keeps it from opening (the resume
	// arm would have opened it on an idle chat).
	c, b := deliverChat(t, "ask")
	c.m.dismissDelivery() // close the offer the resume arm opened
	c.typeText("hello")
	finishWhileIdle(c)
	assert.Eq(t, c.m.deliver == nil, true) // parked behind the draft
	assert.Eq(t, len(c.m.deliveryPending), 1)

	c.key("enter") // the draft resolves the offer; the results ride it
	c.pump()
	assert.Eq(t, len(c.m.deliveryPending), 0)
	text := requestUser(t, b, 0)
	assert.Contains(t, text, "[background task #1 finished") // the offered result
	assert.Contains(t, text, "hello")
	// Both held results rode the message (the take-all prepend), once each.
	assert.Eq(t, len(taskEvents(t, c.m.live.Path, core.EvTaskDelivered)), 2)
}

func TestDelivery_AutoStartsTurnAfterIdle(t *testing.T) {
	// The resume arm fires as soon as the session opens idle: the held
	// result goes to the agent with no prompt.
	c, b := deliverChat(t, "auto")
	c.pump()
	assert.Eq(t, len(b.prov.Requests), 1)
	assert.Contains(t, requestUser(t, b, 0), "[background task #1 finished")
	assert.Contains(t, requestUser(t, b, 0), tasks.UntrustedNote)
	assert.Eq(t, len(taskEvents(t, c.m.live.Path, core.EvTaskDelivered)), 1)
}

func TestDelivery_AutoDraftHolds(t *testing.T) {
	// A fresh finish while a draft is in the box parks the auto run until
	// the draft clears; the resume arm's run is pumped away first.
	c, _ := deliverChat(t, "auto")
	c.pump()
	c.typeText("half a thought")
	finishWhileIdle(c)
	assert.Eq(t, c.m.running(), false)
	c.now = c.now.Add(time.Minute)
	c.update(parkedTickMsg{})
	assert.Eq(t, c.m.running(), false) // no run while the draft holds
	assert.Eq(t, c.m.input.Value(), "half a thought")
}

func TestDelivery_Never(t *testing.T) {
	c, b := deliverChat(t, "never")
	armedDelivery(c)
	c.idle()
	c.update(parkedTickMsg{})
	assert.Eq(t, len(b.prov.Requests), 0)
	assert.Eq(t, len(c.m.live.Tasks.Held()), 1)
}

func TestDelivery_MultipleResultsOnePrompt(t *testing.T) {
	b := newTestBackend(t, fake.Turn{Text: "ok"})
	b.tasks = true
	b.delivery = "ask"
	b.pending = []core.PendingTask{{ID: 1, Text: "r1"}, {ID: 3, Text: "r3"}}
	c := newTestChat(t, b)
	if c.m.deliver == nil {
		t.Fatal("no delivery offer")
	}
	assert.Contains(t, ansi.Strip(c.m.prompt()), "tasks #1, #3 finished")
	c.submit("y")
	c.pump()
	text := requestUser(t, b, 0)
	assert.Contains(t, text, "r1")
	assert.Contains(t, text, "r3")
	del := taskEvents(t, c.m.live.Path, core.EvTaskDelivered)
	assert.Eq(t, len(del), 2)
	assert.Eq(t, len(c.m.live.Tasks.Held()), 0)
}

func TestDelivery_FreeTextAnswerRunsAsMessage(t *testing.T) {
	// Not y and not n: the typed text is a plain message; the offer's
	// results ride it in front.
	c, b := deliverChat(t, "ask")
	armedDelivery(c)
	c.submit("please summarize the results")
	c.pump()
	assert.Eq(t, len(b.prov.Requests), 1)
	text := requestUser(t, b, 0)
	assert.Contains(t, text, "[background task #1 finished")
	assert.Contains(t, text, "please summarize the results")
	assert.Eq(t, len(taskEvents(t, c.m.live.Path, core.EvTaskDelivered)), 1)
}

func TestDelivery_CancelledTurnDoesNotRehold(t *testing.T) {
	c, _ := deliverChat(t, "ask")
	armedDelivery(c)
	c.idle()
	c.submit("y")
	c.key("esc")
	c.pumpUntil(func(tea.Msg) bool { return !c.m.running() })
	assert.Eq(t, len(c.m.deliveryPending), 0)
	assert.Eq(t, len(c.m.live.Tasks.Held()), 0) // delivered stays delivered
	assert.Eq(t, len(taskEvents(t, c.m.live.Path, core.EvTaskDelivered)), 1)
}

func TestDelivery_NewResultWhilePromptOpenStaysHeld(t *testing.T) {
	c, _ := deliverChat(t, "ask")
	armedDelivery(c)
	c.idle()
	if c.m.deliver == nil {
		t.Fatal("prompt did not open")
	}
	// A second result finishes while the prompt is open: not in its snapshot.
	c.m.live.Tasks.StartShell("echo two", 0, "owner")
	// answer y: only id 1 goes; the second result arms a fresh prompt.
	c.submit("y")
	c.pump()
	assert.Eq(t, len(c.m.live.Tasks.Held()), 1)
}

func TestDelivery_UntrustedFraming(t *testing.T) {
	c, b := deliverChat(t, "ask")
	armedDelivery(c)
	c.idle()
	c.submit("y")
	c.pump()
	assert.Contains(t, requestUser(t, b, 0), tasks.UntrustedNote)
}

func TestDelivery_SessionSwitchResolvesOffer(t *testing.T) {
	// A parked delivery offer (or an armed auto run) belongs to its
	// session: switching with /new must resolve it, not fire it against
	// the new session's manager.
	b := newTestBackend(t, fake.Turn{Text: "ok"}, fake.Turn{Text: "ok"})
	b.tasks = true
	b.delivery = "ask"
	b.pending = []core.PendingTask{{ID: 1, Text: heldTaskText}}
	c := newTestChat(t, b)
	armedDelivery(c)
	c.idle()
	if c.m.deliver == nil {
		t.Fatal("no delivery offer")
	}
	// Decline while typing recently, so the re-arm stays parked behind the
	// idle wait rather than re-opening: the offer is closed but armed.
	c.submit("n")
	assert.Eq(t, len(c.m.deliveryPending), 1)
	b.pending = nil // the fresh session starts with nothing held
	c.newSession()
	assert.Eq(t, c.m.deliver == nil, true)
	assert.Eq(t, len(c.m.deliveryPending), 0)
	assert.Eq(t, len(b.prov.Requests), 0)
}

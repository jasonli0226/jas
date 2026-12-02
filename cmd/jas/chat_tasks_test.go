package main

import (
	"context"
	"runtime"
	"testing"
	"time"

	"github.com/jasonli0226/jas-agent/core"
	"github.com/jasonli0226/jas-agent/internal/assert"
	"github.com/jasonli0226/jas-agent/internal/testutil"
	"github.com/jasonli0226/jas-agent/providers/fake"
	"github.com/jasonli0226/jas-agent/tasks"
	"github.com/jasonli0226/jas-agent/tui"
)

var taskToolNames = []string{"task_shell", "task_status", "task_output", "task_stop"}

// finishTask starts command as an owner task and waits until it has ended
// and its result is held.
func finishTask(t *testing.T, live *tui.Live, command string) {
	t.Helper()
	if live.Tasks == nil {
		t.Fatal("chat session has no task manager")
	}
	task, err := live.Tasks.StartShell(command, 0, "owner")
	assert.NoErr(t, err)
	deadline := time.Now().Add(10 * time.Second)
	for {
		got, _ := live.Tasks.Get(task.ID)
		if got.State != tasks.StateRunning {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("task %d still running", task.ID)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestChatSession_HasTaskTools(t *testing.T) {
	b := &chatBackend{e: testEnv(t)}
	live, err := b.NewSession("m", core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	t.Cleanup(func() { _ = live.Close("ok", 0) })
	reg := live.Session.Executor().Reg
	for _, name := range taskToolNames {
		if _, ok := reg.Get(name); !ok {
			t.Errorf("chat session has no %s tool", name)
		}
	}
	if live.Tasks == nil {
		t.Error("chat session has no task manager")
	}
	for _, name := range taskToolNames {
		if _, ok := dreamRegistry(t.TempDir(), nil).Get(name); ok {
			t.Errorf("jas dream registers %s", name)
		}
	}
}

// jas run offers the model no task tools.
func TestCLI_RunHasNoTaskTools(t *testing.T) {
	url, bodies := testutil.FakeOpenAI(t, []fake.Turn{{Text: "ok"}})
	_, errOut, code := runJas(t, []string{"JAS_MODEL=m", "JAS_BASE_URL=" + url, "JAS_API_KEY=test"}, "run", "q")
	assert.Eq(t, code, 0)
	reqs := bodies()
	if len(reqs) == 0 {
		t.Fatalf("no request sent (stderr %q)", errOut)
	}
	assert.Contains(t, string(reqs[0]), `"name":"shell"`)
	for _, name := range taskToolNames {
		assert.NotContains(t, string(reqs[0]), `"`+name+`"`)
	}
}

// auto_continue_tasks is chat-only: a valid value must not change jas run.
func TestRun_AutoContinueSettingIgnored(t *testing.T) {
	for _, v := range []string{"", "ask", "auto", "never"} {
		env := []string{"JAS_MODEL=m", "JAS_BASE_URL=", "JAS_API_KEY=test"}
		if v != "" {
			env = append(env, "JAS_AUTO_CONTINUE_TASKS="+v)
		}
		url, bodies := testutil.FakeOpenAI(t, []fake.Turn{{Text: "ok"}})
		env = append(env, "JAS_BASE_URL="+url)
		_, _, code := runJas(t, env, "run", "q")
		assert.Eq(t, code, 0)
		if reqs := bodies(); len(reqs) != 1 {
			t.Fatalf("auto_continue_tasks=%q: %d requests, want 1", v, len(reqs))
		}
	}
}

func TestChatSession_InjectDeliversHeld(t *testing.T) {
	url, bodies := testutil.FakeOpenAI(t, []fake.Turn{
		{Calls: []fake.Call{{Name: "task_status", Args: `{}`}}},
		{Text: "done"},
	})
	e := testEnv(t)
	e.cfg.BaseURL = url
	b := &chatBackend{e: e}
	live, err := b.NewSession("m", core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	finishTask(t, live, "echo hi")
	res, err := live.Session.Send(context.Background(), "go")
	assert.NoErr(t, err)
	assert.Eq(t, res.Final, "done")
	assert.NoErr(t, live.Close("ok", 0))

	reqs := bodies()
	assert.Eq(t, len(reqs), 2)
	const head = "[background task #1 finished: shell `echo hi`"
	assert.NotContains(t, string(reqs[0]), head)
	assert.Contains(t, string(reqs[1]), head)
	assert.Contains(t, string(reqs[1]), tasks.UntrustedNote)

	inj := eventsOf(t, live.Path, core.EvInjected)
	assert.Eq(t, len(inj), 1)
	ids, _ := inj[0]["tasks"].([]any)
	assert.Eq(t, len(ids), 1)
	assert.Eq(t, ids[0], any(1.0))
	del := eventsOf(t, live.Path, core.EvTaskDelivered)
	assert.Eq(t, len(del), 1)
	assert.Eq(t, del[0]["task_id"], any(1.0))
	assert.Eq(t, del[0]["via"], any("inject"))
}

func TestClose_StopsTasks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses POSIX sleep")
	}
	b := &chatBackend{e: testEnv(t)}
	live, err := b.NewSession("m", core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	_, err = live.Tasks.StartShell("sleep 300", 0, "owner")
	assert.NoErr(t, err)
	done := make(chan error, 1)
	go func() { done <- live.Close("ok", 0) }()
	select {
	case err := <-done:
		assert.NoErr(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("Close did not stop the task")
	}
	finished, ended := -1, -1
	for i, ev := range testutil.ReadEvents(t, live.Path) {
		switch ev["type"] {
		case core.EvTaskFinished:
			finished = i
			assert.Eq(t, ev["state"], any("stopped"))
		case core.EvSessionEnded:
			ended = i
		}
	}
	if finished < 0 || ended < 0 || finished > ended {
		t.Fatalf("task_finished at %d, session_ended at %d", finished, ended)
	}
}

func TestResume_PendingTaskDelivered(t *testing.T) {
	b := &chatBackend{e: testEnv(t, fake.Turn{Text: "a"})}
	live, err := b.NewSession("m", core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	finishTask(t, live, "echo hi")
	assert.NoErr(t, live.Close("ok", 0))

	resumed, _, err := b.Resume(live.Path, core.NewQuietUI(), core.AllowAll{})
	assert.NoErr(t, err)
	t.Cleanup(func() { _ = resumed.Close("ok", 0) })
	if resumed.Tasks == nil {
		t.Fatal("resumed session has no task manager")
	}
	note, ids := resumed.Tasks.Deliver("message")
	assert.Contains(t, note, "[background task #1 finished: shell `echo hi`")
	assert.Eq(t, len(ids), 1)
	again, _ := resumed.Tasks.Deliver("message")
	assert.Eq(t, again, "")
	next, err := resumed.Tasks.StartShell("true", 0, "owner")
	assert.NoErr(t, err)
	assert.Eq(t, next.ID, 2) // ids continue after the replayed ones
}

package tui

import (
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/session"
	"github.com/tokuhirom/ashron/internal/thread"
)

func chdirRepo(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	if err := os.WriteFile("a.txt", []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"init", "--quiet", "-b", "main"}, {"config", "user.name", "u"}, {"config", "user.email", "u@example.com"},
		{"add", "."}, {"commit", "--quiet", "-m", "first"},
	} {
		if out, err := exec.Command("git", args...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// newOrchestrator serves the orchestrator with main and all threads with threads.
func newOrchestrator(t *testing.T, main, threads []api.Message) (*SimpleModel, *[]api.ChatCompletionRequest) {
	t.Helper()
	var requests []api.ChatCompletionRequest
	mainCalls, threadCalls := 0, 0
	next := func(replies []api.Message, n *int) []api.StreamResponse {
		if *n >= len(replies) {
			t.Error("unexpected request")
			return reply(api.Message{Content: "?"})
		}
		*n++
		return reply(replies[*n-1])
	}
	server := newDummyChatServer(t, func(_ int, req api.ChatCompletionRequest) []api.StreamResponse {
		if strings.Contains(req.Messages[0].Content, "An orchestrator gave you a task") {
			return next(threads, &threadCalls)
		}
		requests = append(requests, req)
		return next(main, &mainCalls)
	})
	t.Cleanup(server.Close)
	m := newE2EModel(t, server.URL)
	m.width, m.height = 100, 40
	if err := m.Orchestrate(true); err != nil {
		t.Fatal(err)
	}
	return m, &requests
}

func waitIdle(t *testing.T, m *SimpleModel) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); m.agent.Threads.Running() > 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the thread does not end")
		}
	}
}

func TestOrchestratorDelegatesAndMerges(t *testing.T) {
	chdirRepo(t)
	m, requests := newOrchestrator(t,
		[]api.Message{
			toolCalls(tool("c1", "start_thread", `{"title":"Change a","prompt":"write two"}`)),
			{Content: "one thread is working"},
			toolCalls(tool("c2", "read_thread", `{"id":"thread-1"}`)),
			toolCalls(tool("c3", "merge_thread", `{"id":"thread-1"}`)),
			{Content: "all done"},
		},
		[]api.Message{
			toolCalls(tool("t1", "write_file", `{"path":"a.txt","content":"two\n"}`)),
			{Content: "REPORT: wrote two"},
		})
	run(t, m, m.SendMessage("change a"))
	waitIdle(t, m)
	for _, tool := range (*requests)[0].Tools {
		if name := tool.Function.Name; name == "write_file" || name == "spawn_subagent" {
			t.Errorf("the orchestrator has %s", name)
		}
	}
	if got, _ := os.ReadFile("a.txt"); string(got) != "one\n" {
		t.Fatalf("a.txt = %q before the merge", got)
	}

	// Nothing but the tick tells the model that the thread has finished.
	run(t, m, m.handleThreadTick())
	if !m.waitingForApproval {
		t.Fatalf("the merge must wait for approval:\n%s", displayed(m))
	}
	if out := displayed(m); !strings.Contains(out, "a.txt | 2 +-") || !strings.Contains(out, "✓ thread-1 (Change a): finished") {
		t.Errorf("the display lacks the summary or the news:\n%s", out)
	}
	last := (*requests)[3].Messages
	if !strings.Contains(last[len(last)-1].Content, "REPORT: wrote two") {
		t.Errorf("read_thread returned %q", last[len(last)-1].Content)
	}
	run(t, m, press(m, "y"))
	if got, _ := os.ReadFile("a.txt"); string(got) != "two\n" {
		t.Errorf("a.txt = %q after the merge", got)
	}
	if cmd := m.handleThreadTick(); cmd != nil {
		t.Error("the thread was reported twice")
	}
	if view := m.renderFooter(); !strings.Contains(view, "ORCHESTRATOR") || !strings.Contains(view, "✓ thread-1") {
		t.Errorf("footer:\n%s", view)
	}
}

func TestThreadApprovalAndUserMessage(t *testing.T) {
	chdirRepo(t)
	m, requests := newOrchestrator(t,
		[]api.Message{
			toolCalls(tool("c1", "start_thread", `{"title":"Run","prompt":"run it"}`)),
			{Content: "working"},
		},
		[]api.Message{
			toolCalls(tool("t1", "execute_command", `{"command":"echo hi"}`)),
			{Content: "rejected"},
			{Content: "second answer"},
		})
	run(t, m, m.SendMessage("go"))
	nextRequest(t, m)
	if view := m.renderFooter(); !strings.Contains(view, "thread-1 asks: execute_command: echo hi") {
		t.Errorf("footer:\n%s", view)
	}
	ctrl(m, 'r')
	waitIdle(t, m)

	run(t, m, m.submit("/threads send thread-1 don't stop"))
	waitIdle(t, m)
	run(t, m, m.submit("/threads show thread-1"))
	if out := displayed(m); !strings.Contains(out, "Sent to thread-1: don't stop") || !strings.Contains(out, "second answer") {
		t.Errorf("display:\n%s", out)
	}
	if len(*requests) != 2 {
		t.Errorf("%d requests of the orchestrator", len(*requests))
	}
}

func TestStoppedThreadsDoNotWakeTheOrchestrator(t *testing.T) {
	chdirRepo(t)
	m, requests := newOrchestrator(t,
		[]api.Message{
			toolCalls(tool("c1", "start_thread", `{"title":"Run","prompt":"run it"}`)),
			{Content: "working"},
			{Content: "I see"},
		},
		[]api.Message{toolCalls(tool("t1", "execute_command", `{"command":"echo hi"}`))})
	run(t, m, m.SendMessage("go"))
	nextRequest(t, m)
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}); cmd != nil {
		t.Error("the first Ctrl+C must not exit while threads are running")
	}
	waitIdle(t, m)
	if cmd := m.handleThreadTick(); cmd != nil {
		t.Error("the orchestrator goes on although the user stopped everything")
	}
	run(t, m, m.SendMessage("what now?"))
	if !slices.ContainsFunc((*requests)[2].Messages, func(msg api.Message) bool {
		return strings.Contains(msg.Content, "thread-1: stopped")
	}) {
		t.Error("the orchestrator was not told that the thread was stopped")
	}

	// The threads come back with the session.
	sess, err := session.Load(m.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	m.Close()
	resumed, err := NewSimpleModel(m.config, sess)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(resumed.Close)
	if !resumed.orchestrating() || len(resumed.threads) != 1 || resumed.threads[0].Status != thread.StatusStopped {
		t.Errorf("threads after the restart: %+v", resumed.threads)
	}
	if !strings.Contains(resumed.messages[0].Content, "the orchestrator of several coding agents") {
		t.Error("the resumed session has the wrong system prompt")
	}
}

func TestOrchestrateNeedsARepository(t *testing.T) {
	t.Chdir(t.TempDir())
	m, _ := newLoopModel(t)
	m.width = 200
	run(t, m, m.submit("/orchestrate"))
	if m.orchestrating() || !strings.Contains(displayed(m), "needs a Git repository") {
		t.Errorf("display:\n%s", displayed(m))
	}
}

func TestTypingDoesNotAnswerAnApprovalThatJustAppeared(t *testing.T) {
	t.Chdir(t.TempDir())
	m, _ := newLoopModel(t)
	press(m, "h")
	m.pendingToolCalls = []api.ToolCall{tool("c1", "write_file", `{"path":"x","content":"x"}`)}
	m.askForApproval()
	press(m, "y")
	if !m.waitingForApproval {
		t.Fatal("typing approved the call")
	}
	m.lastKey = time.Now().Add(-2 * typingPause)
	press(m, "y")
	if m.waitingForApproval {
		t.Error("the deliberate answer was ignored")
	}
}

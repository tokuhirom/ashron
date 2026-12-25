package tui

import (
	"os"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tokuhirom/ashron/internal/agent"
	"github.com/tokuhirom/ashron/internal/api"
)

func reply(delta api.Message) []api.StreamResponse {
	return []api.StreamResponse{{Choices: []api.Choice{{Delta: delta, FinishReason: "stop"}}}}
}

func toolCalls(tcs ...api.ToolCall) api.Message {
	for i := range tcs {
		tcs[i].Index, tcs[i].Type = i, "function"
	}
	return api.Message{ToolCalls: tcs}
}

func tool(id, name, args string) api.ToolCall {
	return api.ToolCall{ID: id, Function: api.FunctionCall{Name: name, Arguments: args}}
}

// newLoopModel returns a model whose conversation is served by replies. The
// requests it receives are appended to the returned slice.
func newLoopModel(t *testing.T, replies ...api.Message) (*SimpleModel, *[]api.ChatCompletionRequest) {
	t.Helper()
	var requests []api.ChatCompletionRequest
	server := newDummyChatServer(t, func(call int, req api.ChatCompletionRequest) []api.StreamResponse {
		requests = append(requests, req)
		if call >= len(replies) {
			t.Errorf("unexpected request %d", call)
			return reply(api.Message{Content: "?"})
		}
		return reply(replies[call])
	})
	t.Cleanup(server.Close)
	m := newE2EModel(t, server.URL)
	return m, &requests
}

func press(m *SimpleModel, text string) tea.Cmd {
	_, cmd := m.Update(tea.KeyPressMsg{Text: text, Code: []rune(text)[0]})
	return cmd
}

func displayed(m *SimpleModel) string { return strings.Join(m.displayContent, "\n") }

// The tools and the project instructions must reach the model whatever the
// user writes and in whatever language.
func TestEveryPromptGetsAllToolsAndAgentsMD(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("AGENTS.md", []byte("PROJECT RULE"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, requests := newLoopModel(t, api.Message{Content: "はい"})
	if err := runCommandLoop(m, m.SendMessage("バグ直して"), 10); err != nil {
		t.Fatal(err)
	}
	req := (*requests)[0]
	if !strings.Contains(req.Messages[0].Content, "PROJECT RULE") {
		t.Error("AGENTS.md was not sent")
	}
	for _, name := range []string{"search_and_replace", "write_file", "execute_command"} {
		if !slices.ContainsFunc(req.Tools, func(d api.Tool) bool { return d.Function.Name == name }) {
			t.Errorf("%s was not offered", name)
		}
	}
}

func TestApprovalShowsDiffAndApplies(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("a.txt", []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ := newLoopModel(t,
		toolCalls(tool("c1", "search_and_replace", `{"path":"a.txt","search":"old","replace":"new"}`)),
		api.Message{Content: "done"})
	if err := runCommandLoop(m, m.SendMessage("edit"), 10); err != nil {
		t.Fatal(err)
	}
	if !m.waitingForApproval {
		t.Fatal("the edit must wait for approval")
	}
	if got, _ := os.ReadFile("a.txt"); string(got) != "old\n" {
		t.Fatal("the file changed before the approval")
	}
	if out := displayed(m); !strings.Contains(out, "1  old") || !strings.Contains(out, "1  new") {
		t.Errorf("the diff is not shown:\n%s", out)
	}
	if err := runCommandLoop(m, press(m, "y"), 10); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile("a.txt"); string(got) != "new\n" {
		t.Errorf("file = %q", got)
	}
}

func TestRejectAnswersEveryToolCall(t *testing.T) {
	t.Chdir(t.TempDir())
	m, requests := newLoopModel(t,
		toolCalls(tool("c1", "write_file", `{"path":"x","content":"x"}`), tool("c2", "write_file", `{"path":"y","content":"y"}`)),
		api.Message{Content: "ok, differently"})
	if err := runCommandLoop(m, m.SendMessage("edit"), 10); err != nil {
		t.Fatal(err)
	}
	if err := runCommandLoop(m, press(m, "n"), 10); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("x"); err == nil {
		t.Error("a rejected edit was applied")
	}
	if err := runCommandLoop(m, m.SendMessage("do it differently"), 10); err != nil {
		t.Fatal(err)
	}
	answered := map[string]bool{}
	for _, msg := range (*requests)[1].Messages {
		if msg.Role == "tool" {
			answered[msg.ToolCallID] = true
		}
	}
	if !answered["c1"] || !answered["c2"] {
		t.Errorf("unanswered tool calls: %v", answered)
	}
}

func TestResultsAfterCancelAreIgnored(t *testing.T) {
	m, _ := newLoopModel(t)
	m.SendMessage("hello")
	run := m.run
	m.cancelCurrentRequest()
	before := len(m.messages)

	m.Update(turnDoneMsg{run: run, messages: []api.Message{{Role: "user", Content: "stale"}}, completion: &api.Completion{
		Message: toolCalls(tool("c1", "execute_command", `{"command":"touch evil"}`)),
	}})
	m.Update(toolDoneMsg{run: run, message: api.NewToolMessage("c1", "stale")})
	if len(m.messages) != before || m.loading || len(m.pendingToolCalls) != 0 {
		t.Errorf("a stale result changed the conversation: %+v", m.messages)
	}
}

func TestPlanModeIsAnnouncedAndEnforced(t *testing.T) {
	t.Chdir(t.TempDir())
	m, requests := newLoopModel(t,
		toolCalls(tool("c1", "write_file", `{"path":"x","content":"x"}`)),
		api.Message{Content: "1. plan"})
	m.policy.SetMode(agent.ModePlan)
	if err := runCommandLoop(m, m.SendMessage("plan it"), 20); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("x"); err == nil {
		t.Error("plan mode allowed an edit")
	}
	var all strings.Builder
	for _, msg := range (*requests)[0].Messages {
		all.WriteString(strings.ToLower(msg.Content))
	}
	if !strings.Contains(all.String(), "plan mode") {
		t.Error("the model was not told about plan mode")
	}
}

func TestSanitizeForDisplay(t *testing.T) {
	if got := sanitizeForDisplay("a\x1b[2Jb\tc\u009bd"); got != "a[2Jb    cd" {
		t.Errorf("got %q", got)
	}
}

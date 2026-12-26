package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/subagent"
	"github.com/tokuhirom/ashron/internal/tools"
)

// scriptedModel answers the n-th request with the n-th reply.
type scriptedModel struct {
	t        *testing.T
	replies  []func(http.ResponseWriter)
	requests []api.ChatCompletionRequest
}

func (m *scriptedModel) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req api.ChatCompletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		m.t.Error(err)
	}
	m.requests = append(m.requests, req)
	if len(m.requests) > len(m.replies) {
		m.t.Errorf("unexpected request %d", len(m.requests))
		http.Error(w, "unexpected", http.StatusBadRequest)
		return
	}
	m.replies[len(m.requests)-1](w)
}

func (m *scriptedModel) last() []api.Message { return m.requests[len(m.requests)-1].Messages }

func chunk(w http.ResponseWriter, msg api.Message, finish string) {
	b, _ := json.Marshal(api.StreamResponse{Choices: []api.Choice{{Delta: msg, FinishReason: finish}}})
	_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
}

func text(s string) func(http.ResponseWriter) {
	return func(w http.ResponseWriter) { chunk(w, api.Message{Content: s}, "stop") }
}

func calls(tcs ...api.ToolCall) func(http.ResponseWriter) {
	for i := range tcs {
		tcs[i].Index, tcs[i].ID = i, fmt.Sprintf("tc%d", i)
	}
	return func(w http.ResponseWriter) { chunk(w, api.Message{ToolCalls: tcs}, "tool_calls") }
}

func newTestAgent(t *testing.T, replies ...func(http.ResponseWriter)) (*Agent, *scriptedModel) {
	t.Helper()
	dir := t.TempDir()
	t.Chdir(dir)
	model := &scriptedModel{t: t, replies: replies}
	srv := httptest.NewServer(model)
	t.Cleanup(srv.Close)

	toolsCfg := &config.ToolsConfig{
		AutoApproveTools: []string{"read_file"}, MaxOutputSize: 50000, CommandTimeout: 10 * time.Second, SandboxMode: "off",
	}
	ctxCfg := &config.ContextConfig{MaxTokens: 32768, AutoCompact: true}
	client := api.NewClient(&config.ProviderConfig{BaseURL: srv.URL}, &config.ModelConfig{Model: "m"}, ctxCfg)
	return New(client, ctxCfg, tools.NewExecutor(toolsCfg, tools.NewResultStore(), nil), NewPolicy(toolsCfg, dir), tools.NewScratchpad()), model
}

func start() []api.Message {
	return []api.Message{api.NewSystemMessage("sys"), api.NewUserMessage("do it")}
}

func TestRunEditsAndReportsBack(t *testing.T) {
	a, model := newTestAgent(t,
		calls(call("read_file", map[string]any{"path": "a.txt"})),
		calls(call("search_and_replace", map[string]any{"path": "a.txt", "search": "old", "replace": "new"})),
		text("done"))
	if err := os.WriteFile("a.txt", []byte("old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.Policy.SetMode(ModeAutoEdit)

	var stdout, stderr bytes.Buffer
	msgs, err := a.RunHeadless(t.Context(), start(), &stdout, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile("a.txt"); string(got) != "new\n" {
		t.Errorf("file = %q", got)
	}
	if stdout.String() != "done\n" {
		t.Errorf("stdout = %q", stdout.String())
	}
	if len(msgs) != 7 {
		t.Errorf("got %d messages", len(msgs))
	}
	if !strings.Contains(model.requests[1].Messages[3].Content, "old") {
		t.Errorf("the model did not get the file: %+v", model.requests[1].Messages)
	}
}

// Every request must offer the editing tools, whatever the prompt says.
func TestRunAlwaysOffersAllTools(t *testing.T) {
	a, model := newTestAgent(t, text("ok"))
	if _, err := a.Run(t.Context(), []api.Message{api.NewUserMessage("バグ直して")}, Events{}); err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, d := range model.requests[0].Tools {
		names[d.Function.Name] = true
	}
	for _, want := range []string{"write_file", "search_and_replace", "execute_command", "grep_files", "find_files"} {
		if !names[want] {
			t.Errorf("%s is missing", want)
		}
	}
}

func TestRunRejectsWhatNobodyApproves(t *testing.T) {
	a, model := newTestAgent(t, calls(command("touch evil")), text("ok"))
	if _, err := a.Run(t.Context(), start(), Events{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat("evil"); err == nil {
		t.Error("the command ran")
	}
	if last := model.last(); !strings.Contains(last[len(last)-1].Content, "Not executed") {
		t.Errorf("unexpected tool result: %+v", last[len(last)-1])
	}
}

func TestTurnRetriesInterruptedReply(t *testing.T) {
	a, _ := newTestAgent(t,
		func(w http.ResponseWriter) { chunk(w, api.Message{Content: "hal"}, "") },
		text("whole"))
	msgs, err := a.Run(t.Context(), start(), Events{})
	if err != nil || msgs[len(msgs)-1].Content != "whole" || len(msgs) != 3 {
		t.Fatalf("msgs %+v, err %v", msgs, err)
	}
}

func TestTurnCompactsWhenContextIsExceeded(t *testing.T) {
	a, model := newTestAgent(t,
		func(w http.ResponseWriter) {
			http.Error(w, `{"error":{"message":"too long","code":"context_length_exceeded"}}`, http.StatusBadRequest)
		},
		text("SUMMARY"),
		text("done"))
	msgs, err := a.Run(t.Context(), start(), Events{})
	if err != nil || msgs[len(msgs)-1].Content != "done" {
		t.Fatalf("msgs %+v, err %v", msgs, err)
	}
	if sys := model.last()[0].Content; !strings.Contains(sys, "sys") || !strings.Contains(sys, "SUMMARY") {
		t.Errorf("system message = %q", sys)
	}
}

func TestRunCancelLeavesValidConversation(t *testing.T) {
	a, _ := newTestAgent(t, calls(command("sleep 30"), command("touch second")))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	begin := time.Now()
	msgs, err := a.Run(ctx, start(), Events{
		Approve:   func(context.Context, api.ToolCall) (bool, error) { return true, nil },
		ToolStart: func(api.ToolCall) { time.AfterFunc(100*time.Millisecond, cancel) },
	})
	if !errors.Is(err, context.Canceled) || time.Since(begin) > 5*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(begin))
	}
	if len(msgs) != 5 || msgs[3].ToolCallID != "tc0" || msgs[4].ToolCallID != "tc1" {
		t.Fatalf("tool calls are not all answered: %+v", msgs)
	}
	if _, err := os.Stat("second"); err == nil {
		t.Error("the second command ran after the cancellation")
	}
}

// spawn runs a subagent of the given kind to its end.
func spawn(t *testing.T, a *Agent, def subagent.Definition, cfg SubagentConfig) subagent.AgentSnapshot {
	t.Helper()
	if cfg.Config == nil {
		cfg.Config = &config.Config{}
	}
	a.EnableSubagents(cfg)
	id, err := a.Subagents.Spawn(def, "do it")
	if err != nil {
		t.Fatal(err)
	}
	snap, _, err := a.Subagents.Wait(id, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return snap
}

func TestExploreSubagentCannotEdit(t *testing.T) {
	a, model := newTestAgent(t,
		calls(call("read_file", map[string]any{"path": "a.txt"}), call("write_file", map[string]any{"path": "b.txt", "content": "x"})),
		text("report"))
	if err := os.WriteFile("a.txt", []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	a.Policy.SetMode(ModeAutoEdit)
	def, err := subagent.Find("")
	if err != nil {
		t.Fatal(err)
	}
	if snap := spawn(t, a, def, SubagentConfig{}); snap.LastOutput != "report" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if _, err := os.Stat("b.txt"); err == nil {
		t.Error("the subagent wrote a file")
	}
	for _, d := range model.requests[0].Tools {
		if d.Function.Name == "write_file" || d.Function.Name == "spawn_subagent" {
			t.Errorf("subagents must not be offered %s", d.Function.Name)
		}
	}
	if !strings.Contains(model.last()[3].Content, "hello") {
		t.Errorf("the subagent could not read: %+v", model.last()[3])
	}
}

func TestWorkerSubagentEditsAfterApproval(t *testing.T) {
	a, _ := newTestAgent(t,
		calls(call("write_file", map[string]any{"path": "yes.txt", "content": "x"}), call("write_file", map[string]any{"path": "no.txt", "content": "x"})),
		text("done"))
	def, err := subagent.Find("worker")
	if err != nil {
		t.Fatal(err)
	}
	snap := spawn(t, a, def, SubagentConfig{Approve: func(_ context.Context, id string, _ *Policy, tc api.ToolCall) (bool, error) {
		if id != "subagent-1" {
			t.Errorf("id = %q", id)
		}
		return strings.Contains(tc.Function.Arguments, "yes.txt"), nil
	}})
	if snap.Status != subagent.AgentStatusCompleted {
		t.Fatalf("snapshot = %+v", snap)
	}
	if _, err := os.Stat("yes.txt"); err != nil {
		t.Error("the approved edit is missing")
	}
	if _, err := os.Stat("no.txt"); err == nil {
		t.Error("the rejected edit was applied")
	}
}

func TestSubagentModelAndTools(t *testing.T) {
	a, _ := newTestAgent(t)
	other := &scriptedModel{t: t, replies: []func(http.ResponseWriter){text("from the other model")}}
	srv := httptest.NewServer(other)
	defer srv.Close()
	cfg := &config.Config{
		DefaultContext: config.ContextConfig{MaxTokens: 32768},
		Providers:      map[string]config.ProviderConfig{"p": {BaseURL: srv.URL, Models: map[string]config.ModelConfig{"small": {Model: "small-1"}}}},
	}
	snap := spawn(t, a, subagent.Definition{Name: "x", Model: "small", Tools: []string{"read_*"}}, SubagentConfig{Config: cfg})
	if snap.LastOutput != "from the other model" {
		t.Fatalf("snapshot = %+v", snap)
	}
	if got := other.requests[0].Model; got != "small-1" {
		t.Errorf("model = %q", got)
	}
	for _, d := range other.requests[0].Tools {
		if !strings.HasPrefix(d.Function.Name, "read_") {
			t.Errorf("unexpected tool %s", d.Function.Name)
		}
	}
	if snap := spawn(t, a, subagent.Definition{Name: "x", Model: "nope"}, SubagentConfig{Config: cfg}); !strings.Contains(snap.LastError, "nope") {
		t.Errorf("an unknown model must be reported: %+v", snap)
	}
}

// A model that forgets its subagents is reminded once before it may finish.
func TestRunRemindsOfUncollectedSubagents(t *testing.T) {
	a, model := newTestAgent(t, text("too early"), text("final"))
	a.EnableSubagents(SubagentConfig{Config: &config.Config{}})
	a.Subagents.SetRunner(func(_ context.Context, task subagent.Task) ([]api.Message, error) {
		return append(task.Messages, api.Message{Role: "assistant", Content: "report"}), nil
	})
	if _, err := a.Subagents.Spawn(subagent.Definition{Name: "explore"}, "look"); err != nil {
		t.Fatal(err)
	}
	msgs, err := a.Run(t.Context(), start(), Events{})
	if err != nil || msgs[len(msgs)-1].Content != "final" {
		t.Fatalf("msgs %+v, err %v", msgs, err)
	}
	if last := model.last(); !strings.Contains(last[len(last)-1].Content, "subagent-1") {
		t.Errorf("no reminder: %+v", last[len(last)-1])
	}
}

func TestSystemPromptIncludesAgentsMD(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.WriteFile("AGENTS.md", []byte("always use tabs"), 0o644); err != nil {
		t.Fatal(err)
	}
	if p := SystemPrompt(&config.ToolsConfig{}, nil); !strings.Contains(p, "always use tabs") {
		t.Fatal("AGENTS.md is missing from the system prompt")
	}
}

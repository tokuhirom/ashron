package agent

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/tools"
)

func TestDenyRules(t *testing.T) {
	p := NewPolicy(&config.ToolsConfig{
		Yolo:         true,
		DenyTools:    []string{"fetch_url", "mcp__x__*"},
		DenyCommands: []string{"git push", "/^rm .*-rf/"},
	}, t.TempDir())
	for command, denied := range map[string]bool{
		"git push": true, "git push origin main": true, "make && git  push -f": true, "(cd x; git push)": true,
		"echo $(git push)": true, "rm x -rf": true,
		"git pushx": false, "git status": false, "echo rm": false,
	} {
		args, _ := json.Marshal(tools.ExecuteCommandArgs{Command: command})
		tc := api.ToolCall{Function: api.FunctionCall{Name: "execute_command", Arguments: string(args)}}
		if got := p.Denied(tc) != ""; got != denied {
			t.Errorf("Denied(%q) = %v", command, got)
		}
	}
	for name, denied := range map[string]bool{"fetch_url": true, "mcp__x__y": true, "read_file": false} {
		if got := p.Denied(api.ToolCall{Function: api.FunctionCall{Name: name, Arguments: "{}"}}) != ""; got != denied {
			t.Errorf("Denied(%s) = %v", name, got)
		}
	}
}

func TestRunHeadlessJSON(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	replies := []string{
		`{"choices":[{"delta":{"content":"looking","tool_calls":[{"id":"c1","function":{"name":"list_directory","arguments":"{\"path\":\".\"}"}}]},"finish_reason":"tool_calls"}],"usage":{"total_tokens":5}}`,
		`{"choices":[{"delta":{"content":"done"},"finish_reason":"stop"}],"usage":{"total_tokens":7}}`,
	}
	var requests []api.ChatCompletionRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req api.ChatCompletionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		_, _ = w.Write([]byte("data: " + replies[len(requests)] + "\n\n"))
		requests = append(requests, req)
	}))
	defer srv.Close()

	cfg := &config.ToolsConfig{AutoApproveTools: []string{"list_directory"}, MaxOutputSize: 1000}
	ctxCfg := &config.ContextConfig{MaxTokens: 100000}
	client := api.NewClient(&config.ProviderConfig{BaseURL: srv.URL}, &config.ModelConfig{Model: "m"}, ctxCfg)
	ag := New(client, ctxCfg, tools.NewExecutor(cfg, nil, nil), NewPolicy(cfg, dir), nil)
	var out bytes.Buffer
	if _, err := ag.RunHeadlessJSON(t.Context(), []api.Message{api.NewUserMessage("hi")}, "s1", &out); err != nil {
		t.Fatal(err)
	}

	var types []string
	var last JSONEvent
	for line := range strings.Lines(out.String()) {
		last = JSONEvent{}
		if err := json.Unmarshal([]byte(line), &last); err != nil {
			t.Fatal(err)
		}
		types = append(types, last.Type)
	}
	if got := strings.Join(types, " "); got != "message tool_start tool_end result" {
		t.Errorf("events = %s", got)
	}
	if last.Text != "done" || last.Session != "s1" || last.Usage.TotalTokens != 12 {
		t.Errorf("result = %+v", last)
	}
	for _, d := range requests[0].Tools {
		if d.Function.Name == tools.AskUserTool {
			t.Error("ask_user was offered although nobody can answer")
		}
	}
}

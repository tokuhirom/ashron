package acp

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

// editor plays the client side of the protocol.
type editor struct {
	t      *testing.T
	server *Server
	dec    *json.Decoder
}

type wire struct {
	ID     json.RawMessage `json:"id"`
	Method string          `json:"method"`
	Params struct {
		Update  map[string]any     `json:"update"`
		Options []PermissionOption `json:"options"`
	} `json:"params"`
	Result map[string]any `json:"result"`
	Error  *RPCError      `json:"error"`
}

func (e *editor) send(format string, args ...any) { e.server.handleLine(fmt.Sprintf(format, args...)) }

func (e *editor) next() wire {
	e.t.Helper()
	var w wire
	if err := e.dec.Decode(&w); err != nil {
		e.t.Fatal(err)
	}
	return w
}

// text joins the message chunks up to the next other message, which it returns.
func (e *editor) text() (string, wire) {
	e.t.Helper()
	var text string
	for {
		w := e.next()
		if w.Params.Update["sessionUpdate"] != "agent_message_chunk" {
			return text, w
		}
		text += w.Params.Update["content"].(map[string]any)["text"].(string)
	}
}

func newEditor(t *testing.T, replies ...api.Message) *editor {
	t.Helper()
	t.Chdir(t.TempDir()) // restores the directory the server changes
	calls := 0
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		if calls >= len(replies) { // hang until cancelled
			<-r.Context().Done()
			return
		}
		b, _ := json.Marshal(api.StreamResponse{Choices: []api.Choice{{Delta: replies[calls], FinishReason: "stop"}}})
		calls++
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
	}))
	t.Cleanup(model.Close)

	ctxCfg := &config.ContextConfig{MaxTokens: 65535}
	client := api.NewClient(&config.ProviderConfig{BaseURL: model.URL}, &config.ModelConfig{Model: "m"}, ctxCfg)
	s := NewServer(&config.Config{Tools: config.ToolsConfig{MaxOutputSize: 50000, CommandTimeout: time.Minute, SandboxMode: "off"}}, client, ctxCfg, "test")
	t.Cleanup(s.close)

	r, w := io.Pipe()
	s.encoder = json.NewEncoder(w)
	return &editor{t: t, server: s, dec: json.NewDecoder(r)}
}

func (e *editor) newSession(cwd string) string {
	e.t.Helper()
	go e.send(`{"jsonrpc":"2.0","id":1,"method":"session/new","params":{"cwd":%q,"mcpServers":[]}}`, cwd)
	id, _ := e.next().Result["sessionId"].(string)
	if id == "" {
		e.t.Fatal("no session ID")
	}
	return id
}

func TestPromptWithPermission(t *testing.T) {
	e := newEditor(t,
		api.Message{Content: "Writing.", ToolCalls: []api.ToolCall{{ID: "c1", Function: api.FunctionCall{Name: "write_file", Arguments: `{"path":"out.txt","content":"hi"}`}}}},
		api.Message{Content: "Done."})
	cwd := t.TempDir()
	id := e.newSession(cwd)
	e.send(`{"jsonrpc":"2.0","id":2,"method":"session/prompt","params":{"sessionId":%q,"prompt":[{"type":"text","text":"write"}]}}`, id)

	text, ask := e.text()
	if text != "Writing." {
		t.Fatalf("text = %q", text)
	}
	if ask.Method != "session/request_permission" || len(ask.Params.Options) != 3 {
		t.Fatalf("got %+v", ask)
	}
	e.send(`{"jsonrpc":"2.0","id":%s,"result":{"outcome":{"outcome":"selected","optionId":"allow"}}}`, ask.ID)

	if u := e.next().Params.Update; u["sessionUpdate"] != "tool_call" || u["status"] != "in_progress" || u["kind"] != "edit" {
		t.Fatalf("update = %v", u)
	}
	if u := e.next().Params.Update; u["sessionUpdate"] != "tool_call_update" || u["status"] != "completed" {
		t.Fatalf("update = %v", u)
	}
	text, res := e.text()
	if text != "Done." || res.Result["stopReason"] != "end_turn" {
		t.Fatalf("text = %q, result = %+v", text, res)
	}
	if got, _ := os.ReadFile(filepath.Join(cwd, "out.txt")); string(got) != "hi" {
		t.Errorf("file = %q", got)
	}
}

func TestPromptCancel(t *testing.T) {
	e := newEditor(t)
	id := e.newSession(t.TempDir())
	e.send(`{"jsonrpc":"2.0","id":2,"method":"session/prompt","params":{"sessionId":%q,"prompt":[{"type":"text","text":"x"}]}}`, id)
	// The prompt starts in its own goroutine.
	for running := false; !running; time.Sleep(time.Millisecond) {
		e.server.mu.Lock()
		running = e.server.sessions[id].cancel != nil
		e.server.mu.Unlock()
	}
	e.send(`{"jsonrpc":"2.0","method":"session/cancel","params":{"sessionId":%q}}`, id)
	if res := e.next(); res.Result["stopReason"] != "cancelled" {
		t.Fatalf("result = %+v", res)
	}
}

package mcp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/tokuhirom/ashron/internal/config"
)

type echoArgs struct {
	Message string `json:"message"`
}

func testServer() *sdk.Server {
	srv := sdk.NewServer(&sdk.Implementation{Name: "test", Version: "1"}, nil)
	sdk.AddTool(srv, &sdk.Tool{Name: "echo", Description: "Echo a message"},
		func(_ context.Context, _ *sdk.CallToolRequest, a echoArgs) (*sdk.CallToolResult, any, error) {
			switch a.Message {
			case "crash":
				os.Exit(1)
			case "fail":
				return &sdk.CallToolResult{IsError: true, Content: []sdk.Content{&sdk.TextContent{Text: "it failed"}}}, nil, nil
			case "slow":
				time.Sleep(3 * time.Second)
			}
			return &sdk.CallToolResult{Content: []sdk.Content{&sdk.TextContent{Text: "echo: " + a.Message}}}, nil, nil
		})
	return srv
}

// TestMain doubles as a stdio MCP server when started by a test.
func TestMain(m *testing.M) {
	if os.Getenv("ASHRON_TEST_MCP_SERVER") == "1" {
		_ = testServer().Run(context.Background(), &sdk.StdioTransport{})
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func stdioConfig() config.MCPServerConfig {
	return config.MCPServerConfig{Command: os.Args[0], Env: map[string]string{"ASHRON_TEST_MCP_SERVER": "1"}, StartupTimeout: 10 * time.Second, CallTimeout: 10 * time.Second}
}

func newTestManager(t *testing.T, servers map[string]config.MCPServerConfig) *Manager {
	t.Helper()
	m := NewManager(servers, "test")
	t.Cleanup(m.Close)
	return m
}

func TestStdioServer(t *testing.T) {
	m := newTestManager(t, map[string]config.MCPServerConfig{"local": stdioConfig()})

	defs := m.Tools(t.Context())
	if len(defs) != 1 || defs[0].Function.Name != "mcp__local__echo" || defs[0].Function.Description != "Echo a message" {
		t.Fatalf("tools = %+v", defs)
	}
	if schema, _ := json.Marshal(defs[0].Function.Parameters); !strings.Contains(string(schema), `"message"`) {
		t.Fatalf("schema = %s", schema)
	}

	out, _, err := m.Call(t.Context(), "mcp__local__echo", json.RawMessage(`{"message":"hi"}`))
	if err != nil || out != "echo: hi" {
		t.Fatalf("out %q, err %v", out, err)
	}
	if _, _, err := m.Call(t.Context(), "mcp__local__echo", json.RawMessage(`{"message":"fail"}`)); err == nil || !strings.Contains(err.Error(), "it failed") {
		t.Fatalf("err = %v", err)
	}
}

func TestReconnectsAfterCrash(t *testing.T) {
	m := newTestManager(t, map[string]config.MCPServerConfig{"local": stdioConfig()})
	m.Tools(t.Context())
	if _, _, err := m.Call(t.Context(), "mcp__local__echo", json.RawMessage(`{"message":"crash"}`)); err == nil {
		t.Fatal("expected an error from the crashing call")
	}
	for deadline := time.Now().Add(5 * time.Second); m.Status()[0].State == "connected" && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	if out, _, err := m.Call(t.Context(), "mcp__local__echo", json.RawMessage(`{"message":"back"}`)); err != nil || out != "echo: back" {
		t.Fatalf("out %q, err %v", out, err)
	}
}

func TestCallTimeout(t *testing.T) {
	cfg := stdioConfig()
	cfg.CallTimeout = 100 * time.Millisecond
	m := newTestManager(t, map[string]config.MCPServerConfig{"local": cfg})
	m.Tools(t.Context())
	if _, _, err := m.Call(t.Context(), "mcp__local__echo", json.RawMessage(`{"message":"slow"}`)); err == nil || !strings.Contains(err.Error(), "no answer within") {
		t.Fatalf("err = %v", err)
	}
}

func TestHTTPServerWithHeaders(t *testing.T) {
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return testServer() }, nil)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer token" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer srv.Close()

	m := newTestManager(t, map[string]config.MCPServerConfig{
		"ok":  {URL: srv.URL, Headers: map[string]string{"Authorization": "Bearer token"}},
		"bad": {URL: srv.URL, Headers: map[string]string{"Authorization": "Bearer wrong"}},
	})
	if defs := m.Tools(t.Context()); len(defs) != 1 {
		t.Fatalf("tools = %+v, status = %+v", defs, m.Status())
	}
	if out, _, err := m.Call(t.Context(), "mcp__ok__echo", json.RawMessage(`{"message":"hi"}`)); err != nil || out != "echo: hi" {
		t.Fatalf("out %q, err %v", out, err)
	}
	if st := m.Status(); st[0].Name != "bad" || st[0].State != "failed" || st[0].Error == "" {
		t.Fatalf("status = %+v", st)
	}
}

func TestBrokenServerReportsWhy(t *testing.T) {
	m := newTestManager(t, map[string]config.MCPServerConfig{
		"broken": {Command: "sh", Args: []string{"-c", "echo missing token >&2; exit 1"}, StartupTimeout: 5 * time.Second},
	})
	m.Tools(t.Context())
	if st := m.Status()[0]; st.State != "failed" || !strings.Contains(st.Error, "missing token") {
		t.Fatalf("status = %+v", st)
	}
}

func TestExposedName(t *testing.T) {
	if got := exposedName("gh", "get_issue"); got != "mcp__gh__get_issue" {
		t.Errorf("got %q", got)
	}
	a, b := exposedName("s", "a.b"), exposedName("s", "a/b")
	if a == b || invalidNameChars.MatchString(a) {
		t.Errorf("sanitized names must be valid and distinct: %q %q", a, b)
	}
	if long := exposedName("server", strings.Repeat("x", 100)); len(long) > maxToolNameLength {
		t.Errorf("name too long: %d", len(long))
	}
}

package tools

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

func TestWebSearch(t *testing.T) {
	const hit = `"title":"T","url":"https://e.example/x"`
	for provider, tc := range map[string]struct{ request, reply string }{
		"exa":     {"POST /search key", `{"results":[{` + hit + `,"highlights":["found it"]}]}`},
		"tavily":  {"POST /search Bearer key", `{"results":[{` + hit + `,"content":"found it"}]}`},
		"brave":   {"GET /res/v1/web/search key", `{"web":{"results":[{` + hit + `,"description":"found it"}]}}`},
		"searxng": {"GET /search Bearer key", `{"results":[{` + hit + `,"content":"found it"}]}`},
	} {
		var got string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			key := r.Header.Get("x-api-key") + r.Header.Get("Authorization") + r.Header.Get("X-Subscription-Token")
			got = fmt.Sprintf("%s %s %s", r.Method, r.URL.Path, key)
			_, _ = w.Write([]byte(tc.reply))
		}))
		cfg := &config.ToolsConfig{WebSearch: &config.WebSearchConfig{Provider: provider, APIKey: "key", BaseURL: srv.URL}}
		res := WebSearch(t.Context(), cfg, "1", `{"query":"a b"}`)
		srv.Close()
		if got != tc.request {
			t.Errorf("%s: request = %q", provider, got)
		}
		if res.Error != nil || !strings.Contains(res.Output, "https://e.example/x") || !strings.Contains(res.Output, "found it") {
			t.Errorf("%s: %+v", provider, res)
		}
	}
}

func TestWebSearchIsOfferedOnlyIfConfigured(t *testing.T) {
	offered := func(cfg *config.ToolsConfig) bool {
		for _, d := range NewExecutor(cfg, nil, nil).Tools(t.Context()) {
			if d.Function.Name == "web_search" {
				return true
			}
		}
		return false
	}
	if offered(&config.ToolsConfig{}) || !offered(&config.ToolsConfig{WebSearch: &config.WebSearchConfig{}}) {
		t.Error("web_search must be offered only with a provider")
	}
}

func TestFormatAfterEdit(t *testing.T) {
	if _, err := exec.LookPath("gofmt"); err != nil {
		t.Skip("gofmt is not installed")
	}
	t.Chdir(t.TempDir())
	cfg := &config.ToolsConfig{SandboxMode: "off", Formatters: []config.Formatter{
		{Name: "missing", Command: []string{"no-such-formatter", "$FILE"}, Extensions: []string{".go"}},
		{Name: "gofmt", Command: []string{"gofmt", "-w", "$FILE"}, Extensions: []string{".go"}},
	}}
	exec := NewExecutor(cfg, nil, nil)
	edit := func(content string) api.ToolResult {
		return exec.Execute(t.Context(), api.ToolCall{ID: "1", Function: api.FunctionCall{
			Name: "write_file", Arguments: fmt.Sprintf(`{"path":"it's a.go","content":%q}`, content),
		}})
	}
	if res := edit("package  a\n"); !strings.Contains(res.Output, "gofmt reformatted") {
		t.Errorf("output = %q", res.Output)
	}
	if b, _ := os.ReadFile("it's a.go"); string(b) != "package a\n" {
		t.Errorf("file = %q", b)
	}
	if res := edit("package a\n"); strings.Contains(res.Output, "Note: gofmt") {
		t.Errorf("output = %q", res.Output)
	}
	if res := edit("package {"); res.Error != nil || !strings.Contains(res.Output, "gofmt failed") {
		t.Errorf("result = %+v", res)
	}
}

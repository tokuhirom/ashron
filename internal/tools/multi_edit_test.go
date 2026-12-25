package tools

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

func TestMultiEdit(t *testing.T) {
	writeTree(t, map[string]string{"f": "a\nb\nc\n"})

	failing := jsonArgs(MultiEditArgs{Path: "f", Edits: []TextEdit{{Search: "a", Replace: "A"}, {Search: "zzz", Replace: ""}}})
	if res := MultiEdit(nil, "", failing); res.Error == nil || !strings.Contains(res.Output, "edit 2") {
		t.Errorf("got %+v", res)
	}
	if got, _ := os.ReadFile("f"); string(got) != "a\nb\nc\n" {
		t.Fatalf("a failed call changed the file: %q", got)
	}

	args := jsonArgs(MultiEditArgs{Path: "f", Edits: []TextEdit{{Search: "a", Replace: "x\ny"}, {Search: "y\nb", Replace: "z"}}})
	preview := PreviewEdit(api.ToolCall{Function: api.FunctionCall{Name: "multi_edit", Arguments: args}})
	if !strings.Contains(preview, "z") || !strings.Contains(preview, "-") {
		t.Errorf("preview = %q", preview)
	}
	if res := MultiEdit(nil, "", args); res.Error != nil {
		t.Fatal(res.Error)
	}
	if got, _ := os.ReadFile("f"); string(got) != "x\nz\nc\n" {
		t.Errorf("file = %q", got)
	}
}

func TestUpdateTodosSurvivesInSnapshot(t *testing.T) {
	sp := NewScratchpad()
	ConfigureScratchpad(sp)
	t.Cleanup(func() { ConfigureScratchpad(nil) })
	if res := UpdateTodos(nil, "", `{"todos":[{"content":"one","status":"completed"},{"content":"two","status":"in_progress"}]}`); res.Error != nil {
		t.Fatal(res.Error)
	}
	if got := sp.Snapshot(); !strings.Contains(got, "[x] one\n[>] two") {
		t.Errorf("snapshot = %q", got)
	}
	if res := UpdateTodos(nil, "", `{"todos":[{"content":"one","status":"later"}]}`); res.Error == nil {
		t.Error("unknown statuses must be refused")
	}
}

func TestFetchURLLimitsTextNotMarkup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = fmt.Fprintf(w, "<html><head><style>%s</style></head><body><p>the text</p></body></html>", strings.Repeat("x", 5000))
	}))
	defer srv.Close()
	res := FetchURL(t.Context(), &config.ToolsConfig{MaxOutputSize: 1000}, "", jsonArgs(FetchURLArgs{URL: srv.URL}))
	if res.Error != nil || !strings.Contains(res.Output, "the text") || strings.Contains(res.Output, "truncated") {
		t.Errorf("got %q", res.Output)
	}
}

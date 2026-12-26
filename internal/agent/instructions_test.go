package agent

import (
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/subagent"
	"github.com/tokuhirom/ashron/internal/thread"
)

func writeFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for path, content := range files {
		path = filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readCall(path string) api.ToolCall { return call("read_file", map[string]any{"path": path}) }

// requested returns what a request contains, as one text.
func requested(req api.ChatCompletionRequest) string {
	var sb strings.Builder
	for _, m := range req.Messages {
		sb.WriteString(m.Content + "\n")
	}
	return sb.String()
}

func TestNestedInstructionsAreLoadedOnce(t *testing.T) {
	a, model := newTestAgent(t,
		calls(readCall("top.txt")),
		calls(readCall("web/src/a.txt")),
		calls(readCall("web/src/a.txt")),
		text("done"))
	writeFiles(t, ".", map[string]string{
		"AGENTS.md": "ROOT", "top.txt": "x",
		"web/AGENTS.md": "WEB", "web/src/CLAUDE.md": "SRC", "web/src/a.txt": "x",
		"api/AGENTS.md": "API",
	})
	msgs, err := a.Run(t.Context(), start(), Events{})
	if err != nil {
		t.Fatal(err)
	}
	if got := requested(model.requests[1]); strings.Contains(got, "WEB") || strings.Contains(got, "ROOT") {
		t.Errorf("loaded too early:\n%s", got)
	}
	for _, req := range model.requests[2:] {
		got := requested(req)
		if strings.Count(got, "WEB") != 1 || strings.Count(got, "SRC") != 1 || strings.Index(got, "WEB") > strings.Index(got, "SRC") {
			t.Errorf("want WEB and SRC once, in this order:\n%s", got)
		}
		if strings.Contains(got, "API") {
			t.Error("instructions of another directory were loaded")
		}
	}
	if _, nested := LoadedInstructions(msgs); !slices.Equal(nested, []string{"web/AGENTS.md", "web/src/CLAUDE.md"}) {
		t.Errorf("nested = %q", nested)
	}
}

func TestWhichCallsLoadInstructions(t *testing.T) {
	outside := t.TempDir()
	writeFiles(t, outside, map[string]string{"AGENTS.md": "OUTSIDE", "a.txt": "x"})
	a, _ := newTestAgent(t)
	writeFiles(t, ".", map[string]string{
		"web/AGENTS.md": "WEB", "ignored/AGENTS.md": "IGNORED", "node_modules/x/AGENTS.md": "DEP", ".gitignore": "ignored/\n",
	})
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if err := os.Symlink(outside, "link"); err != nil {
		t.Fatal(err)
	}
	cwd, _ := os.Getwd()
	for _, tt := range []struct {
		name   string
		call   api.ToolCall
		result string
		want   bool
	}{
		{"read", readCall("web/a"), "x", true},
		{"absolute path", readCall(filepath.Join(cwd, "web/a")), "x", true},
		{"new file in a new directory", call("write_file", map[string]any{"path": "web/new/a", "content": "x"}), "ok", true},
		{"command", call("execute_command", map[string]any{"command": "ls", "working_dir": "web"}), "x", true},
		{"command in the project", command("ls"), "x", false},
		{"search", call("grep_files", map[string]any{"pattern": "x", "path": "web"}), "x", false},
		{"rejected", readCall("web/a"), notExecuted + "no", false},
		{"invalid arguments", api.ToolCall{Function: api.FunctionCall{Name: "read_file", Arguments: "{"}}, "x", false},
		{"ignored by Git", readCall("ignored/a"), "x", false},
		{"dependency", readCall("node_modules/x/a"), "x", false},
		{"outside", readCall(filepath.Join(outside, "a.txt")), "x", false},
		{"link to outside", readCall("link/a.txt"), "x", false},
	} {
		tt.call.ID = "1"
		in := append(start(), api.Message{Role: "assistant", ToolCalls: []api.ToolCall{tt.call}}, api.NewToolMessage("1", tt.result))
		if got := len(a.addInstructions(t.Context(), in)) > len(in); got != tt.want {
			t.Errorf("%s: loaded = %v", tt.name, got)
		}
	}
}

// A compaction drops the instructions along with the work they were loaded for.
// They come back if that work is still in the conversation or goes on.
func TestNestedInstructionsSurviveCompaction(t *testing.T) {
	a, _ := newTestAgent(t, text("summary"), text("summary"))
	writeFiles(t, ".", map[string]string{"web/AGENTS.md": "WEB"})
	msgs := start()
	add := func(path string) {
		tc := readCall(path)
		tc.ID = "1"
		msgs = append(msgs, api.Message{Role: "assistant", ToolCalls: []api.ToolCall{tc}}, api.NewToolMessage("1", "x"))
		msgs = a.addInstructions(t.Context(), msgs)
	}
	count := func() int { _, nested := LoadedInstructions(msgs); return len(nested) }
	compact := func() {
		var err error
		if msgs, err = a.Compact(t.Context(), msgs); err != nil {
			t.Fatal(err)
		}
	}

	add("web/a")
	for range 9 {
		add("web/a")
	}
	for range 5 {
		add("top")
	}
	compact()
	if count() != 1 {
		t.Errorf("%d files after a compaction that kept work in web", count())
	}
	for range 15 {
		add("top")
	}
	compact()
	if count() != 0 {
		t.Errorf("%d files after a compaction without work in web", count())
	}
	add("web/a")
	if count() != 1 {
		t.Errorf("%d files after the work in web went on", count())
	}
}

func TestNestedInstructionsOfSubagentsAndThreads(t *testing.T) {
	read := func() []func(w http.ResponseWriter) {
		return []func(w http.ResponseWriter){calls(readCall("web/a")), text("done")}
	}
	a, model := newTestAgent(t, slices.Concat(read(), read(), read())...)
	a.EnableSubagents(SubagentConfig{Config: &config.Config{}})
	files := map[string]string{"AGENTS.md": "ROOT", "web/AGENTS.md": "WEB", "web/a": "x"}
	writeFiles(t, ".", files)

	for i, edit := range []bool{true, false} {
		task := subagent.Task{Agent: subagent.Definition{Name: "x", Edit: edit}, Messages: start()[1:], OnText: func(string) {}}
		if _, err := a.runSubagent(t.Context(), task); err != nil {
			t.Fatal(err)
		}
		if got := requested(model.requests[2*i+1]); strings.Contains(got, "WEB") != edit || strings.Contains(got, "ROOT") != edit {
			t.Errorf("edit = %v:\n%s", edit, got)
		}
	}

	// A thread reads the files of its own worktree.
	worktree := t.TempDir()
	files["web/AGENTS.md"] = "WORKTREE"
	writeFiles(t, worktree, files)
	if _, err := a.runThread(t.Context(), thread.Task{ID: "thread-1", Dir: worktree, Messages: start()[1:], OnText: func(string) {}}); err != nil {
		t.Fatal(err)
	}
	if got := requested(model.requests[5]); !strings.Contains(got, "WORKTREE") || strings.Contains(got, "WEB") {
		t.Errorf("thread:\n%s", got)
	}
}

func TestLoadedInstructionsOfPrompt(t *testing.T) {
	configDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", configDir)
	repo := t.TempDir()
	writeFiles(t, configDir, map[string]string{"ashron/AGENTS.md": "GLOBAL"})
	writeFiles(t, repo, map[string]string{".git/HEAD": "", "CLAUDE.md": "ROOT", "sub/AGENTS.md": "SUB"})
	t.Chdir(filepath.Join(repo, "sub"))

	prompt := SystemPrompt(&config.ToolsConfig{}, nil)
	general, nested := LoadedInstructions([]api.Message{api.NewSystemMessage(prompt)})
	want := []string{filepath.Join(configDir, "ashron", "AGENTS.md"), filepath.Join("..", "CLAUDE.md"), "AGENTS.md"}
	if !slices.Equal(general, want) || len(nested) != 0 {
		t.Errorf("general = %q, nested = %q", general, nested)
	}
}

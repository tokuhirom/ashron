package agent

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/thread"
	"github.com/tokuhirom/ashron/internal/tools"
)

func TestThreadToolsWorkInTheWorktree(t *testing.T) {
	a, model := newTestAgent(t,
		calls(
			call("write_file", map[string]any{"path": "sub/new.txt", "content": "needle\n"}),
			call("grep_files", map[string]any{"pattern": "needle"}),
			call("execute_command", map[string]any{"command": "pwd"}),
			call("start_thread", map[string]any{"title": "x", "prompt": "x"})),
		text("done"))
	a.EnableSubagents(SubagentConfig{Config: &config.Config{}, Approve: func(_ context.Context, id string, p *Policy, tc api.ToolCall) (bool, error) {
		if tc.Function.Name != "execute_command" || id != "thread-1" {
			t.Errorf("%s asked for %s", id, tc.Function.Name)
		}
		p.AllowForSession(tc)
		return true, nil
	}})
	main, _ := os.Getwd()
	worktree, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if out, err := a.runThread(t.Context(), thread.Task{ID: "thread-1", Dir: worktree, Messages: start()[1:], OnText: func(string) {}}); err != nil {
		t.Fatalf("%v: %+v", err, out)
	}

	if _, err := os.Stat(filepath.Join(worktree, "sub/new.txt")); err != nil {
		t.Error(err)
	}
	if entries, _ := os.ReadDir(main); len(entries) != 0 {
		t.Errorf("the user's directory was changed: %v", entries)
	}
	msgs := model.last()
	results := msgs[len(msgs)-4:]
	if !strings.HasPrefix(results[1].Content, "sub/new.txt:1:") {
		t.Errorf("grep_files: %q", results[1].Content)
	}
	if strings.TrimSpace(results[2].Content) != worktree {
		t.Errorf("pwd: %q, want %s", results[2].Content, worktree)
	}
	if !strings.Contains(results[3].Content, "not available") {
		t.Errorf("a thread started a thread: %q", results[3].Content)
	}
	if !strings.Contains(msgs[0].Content, worktree) || strings.Contains(msgs[0].Content, main) {
		t.Errorf("the prompt names the wrong directory:\n%s", msgs[0].Content)
	}

	// The grant holds in the user's directory and in other worktrees as well.
	pwd := call("execute_command", map[string]any{"command": "pwd"})
	if !a.Policy.AutoApproved(pwd) || !a.Policy.ForWorktree("/other").AutoApproved(tools.ResolvePaths(pwd, "/other")) {
		t.Error("the grant is not shared")
	}
}

func TestWorktreePolicy(t *testing.T) {
	a, _ := newTestAgent(t)
	main, _ := os.Getwd()
	dir := t.TempDir()
	p := a.Policy.ForWorktree(dir)
	write := func(path string) api.ToolCall {
		return call("write_file", map[string]any{"path": path, "content": "x"})
	}
	if !p.AutoApproved(write(filepath.Join(dir, "a"))) {
		t.Error("an edit in the worktree asks")
	}
	for _, path := range []string{filepath.Join(main, "a"), filepath.Join(dir, ".git")} {
		if p.AutoApproved(write(path)) {
			t.Errorf("an edit of %s does not ask", path)
		}
	}
	a.Policy.SetMode(ModePlan)
	if p.Denied(write(filepath.Join(dir, "a"))) == "" {
		t.Error("plan mode does not cover threads")
	}
	if a.Policy.Denied(call("merge_thread", map[string]any{"id": "thread-1"})) == "" {
		t.Error("plan mode allows merges")
	}
}

// In the sandbox a thread can write to its worktree, but not to the user's files.
func TestSandboxOfThread(t *testing.T) {
	if _, err := exec.LookPath("bwrap"); err != nil {
		t.Skip("bwrap is not installed")
	}
	base, err := os.UserHomeDir() // /tmp is hidden in the sandbox
	if err != nil {
		t.Fatal(err)
	}
	base, err = os.MkdirTemp(base, "ashron-test-")
	if err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	main, worktree := filepath.Join(base, "main"), filepath.Join(base, "worktree")
	for _, dir := range []string{main, worktree} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	a, _ := newTestAgent(t)
	t.Chdir(main)
	cfg := *a.Policy.cfg
	cfg.SandboxMode = "auto"
	a.Exec = tools.NewExecutor(&cfg, nil, nil)
	a.Dir = worktree
	res, _ := a.RunTool(t.Context(), call("execute_command", map[string]any{"command": "touch in; touch " + main + "/out"}))
	if _, err := os.Stat(filepath.Join(worktree, "in")); err != nil {
		t.Skipf("the sandbox does not work here: %s", res.Output)
	}
	if _, err := os.Stat(filepath.Join(main, "out")); err == nil {
		t.Error("the thread changed the user's directory")
	}
}

func TestOrdinaryAgentHasNoThreadTools(t *testing.T) {
	a, _ := newTestAgent(t)
	for _, tool := range a.Tools(t.Context()) {
		if tools.IsThreadTool(tool.Function.Name) {
			t.Errorf("%s is offered", tool.Function.Name)
		}
	}
	if res, _ := a.RunTool(t.Context(), call("list_threads", nil)); res.Error == nil {
		t.Error("list_threads ran")
	}
}

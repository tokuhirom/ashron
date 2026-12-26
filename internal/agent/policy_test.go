package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

func call(name string, args map[string]any) api.ToolCall {
	raw, _ := json.Marshal(args)
	return api.ToolCall{ID: "tc", Function: api.FunctionCall{Name: name, Arguments: string(raw)}}
}

func command(cmd string) api.ToolCall { return call("execute_command", map[string]any{"command": cmd}) }

func TestPolicyCommandRules(t *testing.T) {
	p := NewPolicy(&config.ToolsConfig{AutoApproveCommands: []string{`/^git (add|status)( .*)?$/`, "go test ./... | tail"}}, t.TempDir())
	for cmd, want := range map[string]bool{
		"git status":                 true,
		"git add . && git status":    true,
		"go test ./... | tail":       true, // literal rule
		"git add . && rm -rf x":      false,
		"git add .; curl evil":       false,
		"git add .\nrm x":            false,
		"git add . & rm x":           false,
		"git add $(rm x)":            false,
		"git add `rm x`":             false,
		"git status > important.txt": false,
		"rm x":                       false,
	} {
		if got := p.AutoApproved(command(cmd)); got != want {
			t.Errorf("%q: got %v, want %v", cmd, got, want)
		}
	}
	if p.AutoApproved(call("execute_command", map[string]any{"command": "git status", "sandbox_mode": "off"})) {
		t.Error("unsandboxed commands must never match a rule")
	}
	if p.AutoApproved(call("execute_command", map[string]any{"command": "git status", "working_dir": "/"})) {
		t.Error("a working directory outside the workspace needs approval")
	}
}

func TestPolicyExternalSandbox(t *testing.T) {
	cfg := &config.ToolsConfig{SandboxMode: "external", AutoApproveCommands: []string{"make"}}
	p := NewPolicy(cfg, t.TempDir())
	for args, want := range map[string]bool{
		`{"command":"make"}`:                      true,
		`{"command":"make","sandbox_mode":"off"}`: true, // makes no difference here
		`{"command":"rm -rf x"}`:                  false,
	} {
		tc := api.ToolCall{Function: api.FunctionCall{Name: "execute_command", Arguments: args}}
		if got := p.AutoApproved(tc); got != want {
			t.Errorf("AutoApproved(%s) = %v, want %v", args, got, want)
		}
	}
}

func TestPolicyFilesystemBoundary(t *testing.T) {
	workspace, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(workspace, "link")); err != nil {
		t.Fatal(err)
	}
	p := NewPolicy(&config.ToolsConfig{AutoApproveTools: []string{"read_file"}}, workspace)

	for _, tt := range []struct {
		tool, path string
		want       bool
	}{
		{"read_file", filepath.Join(workspace, "new/file"), true},
		{"grep_files", workspace, true},
		{"read_file", filepath.Join(outside, "f"), false},
		{"grep_files", outside, false},
		{"read_file", filepath.Join(workspace, "link", "f"), false},
		{"read_file", filepath.Join(workspace, "..", "f"), false},
		{"multi_edit", filepath.Join(outside, "f"), false},
	} {
		if got := p.AutoApproved(call(tt.tool, map[string]any{"path": tt.path})); got != tt.want {
			t.Errorf("%s %s: got %v, want %v", tt.tool, tt.path, got, tt.want)
		}
	}

	external := call("read_file", map[string]any{"path": filepath.Join(outside, "f")})
	if p.AllowForSession(external) == "" || !p.AutoApproved(external) {
		t.Error("a session grant must cover the directory")
	}
	if p.AutoApproved(call("write_file", map[string]any{"path": filepath.Join(outside, "f")})) {
		t.Error("a read grant must not allow writing")
	}
}

func TestPolicyModes(t *testing.T) {
	workspace := t.TempDir()
	t.Chdir(workspace)
	p := NewPolicy(&config.ToolsConfig{}, workspace)
	edit := call("multi_edit", map[string]any{"path": "a.go", "edits": []any{}})

	if p.AutoApproved(edit) {
		t.Error("default mode must ask for edits")
	}
	p.SetMode(ModeAutoEdit)
	if !p.AutoApproved(edit) {
		t.Error("auto edit mode must accept edits")
	}
	if p.AutoApproved(call("multi_edit", map[string]any{"path": ".git/hooks/pre-commit"})) {
		t.Error("edits below .git must always ask")
	}
	if p.AutoApproved(command("ls")) {
		t.Error("auto edit mode must not accept commands")
	}
	p.SetMode(ModePlan)
	if p.Denied(edit) == "" {
		t.Error("plan mode must refuse edits")
	}
}

func TestPolicyMCPTools(t *testing.T) {
	p := NewPolicy(&config.ToolsConfig{AutoApproveTools: []string{"mcp__gh__get_*"}}, t.TempDir())
	if !p.AutoApproved(call("mcp__gh__get_issue", nil)) {
		t.Error("the wildcard must match")
	}
	other := call("mcp__gh__delete_repo", nil)
	if p.AutoApproved(other) {
		t.Error("unlisted MCP tools must ask")
	}
	p.AllowForSession(other)
	if !p.AutoApproved(other) {
		t.Error("a session grant must cover the tool")
	}
	p.ResetGrants()
	if p.AutoApproved(other) {
		t.Error("grants must not outlive the session")
	}
}

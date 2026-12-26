package agent

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/mcp"
	"github.com/tokuhirom/ashron/internal/tools"
)

// Mode controls how file edits are treated.
type Mode string

const (
	ModeDefault  Mode = "default"
	ModeAutoEdit Mode = "auto_edit" // edits inside the workspace need no approval
	ModePlan     Mode = "plan"      // edits are refused
)

// AccessKind is the kind of filesystem access a tool call needs.
type AccessKind string

const (
	AccessRead  AccessKind = "read"
	AccessWrite AccessKind = "write"
)

// Access is a filesystem access outside the workspace.
type Access struct {
	Kind AccessKind
	Path string
	// Scope is the directory that a session grant covers.
	Scope string
}

// Policy decides which tool calls may run without asking the user. It is safe
// for concurrent use.
type Policy struct {
	cfg *config.ToolsConfig
	// parent is set for the policy of a worktree, which shares the mode and the
	// grants of its parent.
	parent *Policy

	mu        sync.Mutex
	workspace string
	mode      Mode
	fs        map[AccessKind]map[string]bool
	calls     map[string]bool
}

// NewPolicy creates a policy for the given workspace directory.
func NewPolicy(cfg *config.ToolsConfig, workspace string) *Policy {
	p := &Policy{cfg: cfg, workspace: workspace, mode: ModeDefault}
	p.ResetGrants()
	return p
}

// ForWorktree returns the policy for an agent that works in its own worktree.
// Edits there need no approval, because the user's files are not affected. What
// the user has allowed for the session is shared in both directions.
func (p *Policy) ForWorktree(dir string) *Policy {
	return &Policy{cfg: p.cfg, workspace: dir, parent: p}
}

// grants returns the policy that holds the grants.
func (p *Policy) grants() *Policy {
	if p.parent != nil {
		return p.parent
	}
	return p
}

// ResetGrants forgets everything the user allowed for the session.
func (p *Policy) ResetGrants() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fs = map[AccessKind]map[string]bool{AccessRead: {}, AccessWrite: {}}
	p.calls = map[string]bool{}
}

// SetMode switches the mode.
func (p *Policy) SetMode(m Mode) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.mode = m
}

// Mode returns the current mode.
func (p *Policy) Mode() Mode {
	if p.parent != nil {
		if p.parent.Mode() == ModePlan {
			return ModePlan
		}
		return ModeAutoEdit
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.mode
}

// SetWorkspace changes the workspace directory.
func (p *Policy) SetWorkspace(dir string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.workspace = dir
}

// IsEditTool reports whether the tool modifies files directly.
func IsEditTool(name string) bool { return tools.IsEditTool(name) }

// harmlessTools only touch the state of the session itself. Subagents are bound
// by this same policy.
var harmlessTools = map[string]bool{
	"get_tool_result":     true,
	"scratchpad_read":     true,
	"scratchpad_write":    true,
	"memory_list":         true,
	"update_todos":        true,
	tools.AskUserTool:     true,
	"command_output":      true,
	"stop_command":        true,
	"spawn_subagent":      true,
	"list_subagents":      true,
	"wait_subagent":       true,
	"get_subagent_log":    true,
	"send_subagent_input": true,
	"close_subagent":      true,
	// Threads are bound by a policy like this one and keep to their worktrees.
	"start_thread":   true,
	"message_thread": true,
	"read_thread":    true,
	"list_threads":   true,
	"stop_thread":    true,
	"close_thread":   true,
}

// Denied returns why a tool call must not run at all, or "".
func (p *Policy) Denied(tc api.ToolCall) string {
	if p.toolDenied(tc.Function.Name) {
		return "the user's configuration forbids this tool. Don't work around it."
	}
	if tc.Function.Name == "execute_command" {
		var args tools.ExecuteCommandArgs
		if json.Unmarshal([]byte(tc.Function.Arguments), &args) == nil {
			if rule := p.deniedCommand(args.Command); rule != "" {
				return fmt.Sprintf("the user's configuration forbids this command (rule %q). Don't work around it.", rule)
			}
		}
	}
	if p.Mode() == ModePlan && (IsEditTool(tc.Function.Name) || tc.Function.Name == tools.MergeThreadTool) {
		return "plan mode is active, so files cannot be edited. Present the plan; the user leaves plan mode when they want it carried out."
	}
	return ""
}

func (p *Policy) toolDenied(name string) bool { return listed(p.cfg.DenyTools, name) }

// deniedCommand returns the rule that forbids a command, or "". It looks at each
// part of a compound command. This stops a model that means well, but a shell
// offers endless ways to write a command differently.
func (p *Policy) deniedCommand(command string) string {
	parts := []string{strings.TrimSpace(command)}
	for _, part := range strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(";&|\n\r()`{}", r) }) {
		parts = append(parts, strings.Join(strings.Fields(part), " "))
	}
	for _, rule := range p.cfg.DenyCommands {
		for _, part := range parts {
			if isPattern(rule) {
				if ok, err := regexp.MatchString(rule[1:len(rule)-1], part); err == nil && ok {
					return rule
				}
			} else if part == rule || strings.HasPrefix(part, rule+" ") {
				return rule
			}
		}
	}
	return ""
}

// mayChangeFiles reports whether a tool call can change files in the workspace.
func mayChangeFiles(tc api.ToolCall) bool {
	name := tc.Function.Name
	return IsEditTool(name) || name == "execute_command" || name == tools.MergeThreadTool || strings.HasPrefix(name, mcp.ToolPrefix)
}

// AutoApproved reports whether a tool call may run without asking the user.
func (p *Policy) AutoApproved(tc api.ToolCall) bool {
	name := tc.Function.Name
	if p.cfg.Yolo || harmlessTools[name] {
		return true
	}
	if !json.Valid([]byte(tc.Function.Arguments)) {
		return true // never executed; the model just gets the error
	}
	if name == "execute_command" && p.callGranted(tc) {
		return true // the grant covers the working directory as well
	}
	if access, outside, err := p.ExternalAccess(tc); err != nil || (outside && !p.granted(access)) {
		return false
	}
	if p.callGranted(tc) {
		return true
	}

	if name == "execute_command" {
		return p.commandApproved(tc)
	}
	if IsEditTool(name) {
		if touchesGitDir(tc) {
			return false // hooks and config in .git run code later
		}
		if p.Mode() == ModeAutoEdit {
			return true
		}
	}
	if name == "find_files" || name == "grep_files" {
		// Searching reveals no more than reading does.
		return p.listed(name) || p.listed("read_file")
	}
	return p.listed(name)
}

func (p *Policy) listed(name string) bool { return listed(p.cfg.AutoApproveTools, name) }

func listed(patterns []string, name string) bool {
	for _, pattern := range patterns {
		if pattern == name {
			return true
		}
		// Wildcards exist for MCP tools, e.g. mcp__github__get_*.
		if strings.HasPrefix(name, mcp.ToolPrefix) && strings.HasPrefix(pattern, mcp.ToolPrefix) {
			if ok, err := path.Match(pattern, name); err == nil && ok {
				return true
			}
		}
	}
	return false
}

func (p *Policy) commandApproved(tc api.ToolCall) bool {
	var args tools.ExecuteCommandArgs
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return false
	}
	if tools.EffectiveSandboxMode(p.cfg, args) == "off" {
		return false // never run unsandboxed commands without asking
	}
	if p.listed("execute_command") || p.commandRuleMatches(args.Command) {
		return true
	}

	// Every part of a compound command must be allowed on its own. Otherwise a
	// rule like /^git add .*$/ would also allow "git add . && rm -rf x".
	parts, ok := splitCommand(args.Command)
	if !ok || len(parts) < 2 {
		return ok && len(parts) == 1 && p.patternMatches(parts[0])
	}
	for _, part := range parts {
		if !p.commandRuleMatches(part) && !p.patternMatches(part) {
			return false
		}
	}
	return true
}

// commandRuleMatches checks the rules that name one literal command.
func (p *Policy) commandRuleMatches(command string) bool {
	for _, rule := range p.cfg.AutoApproveCommands {
		if rule == command && !isPattern(rule) {
			return true
		}
	}
	return false
}

func (p *Policy) patternMatches(command string) bool {
	for _, rule := range p.cfg.AutoApproveCommands {
		if !isPattern(rule) {
			continue
		}
		ok, err := regexp.MatchString(rule[1:len(rule)-1], command)
		if err != nil {
			slog.Error("Invalid regex in auto_approve_commands", slog.String("rule", rule), slog.Any("error", err))
			continue
		}
		if ok {
			return true
		}
	}
	return false
}

func isPattern(rule string) bool {
	return len(rule) > 2 && strings.HasPrefix(rule, "/") && strings.HasSuffix(rule, "/")
}

// splitCommand splits a command line at ;, &, | and newlines. ok is false when
// it contains substitutions or redirections, which can hide or do anything. It
// deliberately ignores quoting: at worst the user is asked once too often.
func splitCommand(command string) (parts []string, ok bool) {
	if strings.ContainsAny(command, "`<>") || strings.Contains(command, "$(") || strings.Contains(command, "${") {
		return nil, false
	}
	for _, part := range strings.FieldsFunc(command, func(r rune) bool { return strings.ContainsRune(";&|\n\r", r) }) {
		if part = strings.TrimSpace(part); part != "" {
			parts = append(parts, part)
		}
	}
	return parts, len(parts) > 0
}

// AllowForSession remembers the approval of a tool call: the directory for file
// access outside the workspace, the exact command for execute_command, and the
// tool itself for MCP and other tools. It returns a description of the grant, or
// "" when this kind of call is only ever approved once.
func (p *Policy) AllowForSession(tc api.ToolCall) string {
	if access, outside, err := p.ExternalAccess(tc); err != nil {
		return ""
	} else if outside && tc.Function.Name != "execute_command" {
		g := p.grants()
		g.mu.Lock()
		g.fs[access.Kind][access.Scope] = true
		g.mu.Unlock()
		if IsEditTool(tc.Function.Name) {
			return fmt.Sprintf("%s access below %s", access.Kind, access.Scope)
		}
	} else if IsEditTool(tc.Function.Name) {
		return ""
	}
	key := p.callKey(tc)
	g := p.grants()
	g.mu.Lock()
	defer g.mu.Unlock()
	g.calls[key] = true
	return key
}

func (p *Policy) callGranted(tc api.ToolCall) bool {
	g := p.grants()
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.calls[p.callKey(tc)]
}

func (p *Policy) callKey(tc api.ToolCall) string {
	if tc.Function.Name != "execute_command" {
		return tc.Function.Name
	}
	var args tools.ExecuteCommandArgs
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return ""
	}
	key := "$ " + args.Command
	if args.WorkingDir != "" && (p.parent == nil || args.WorkingDir != p.workspace) {
		key += " (in " + args.WorkingDir + ")"
	}
	if strings.EqualFold(strings.TrimSpace(args.SandboxMode), "off") {
		key += " (without sandbox)"
	}
	return key
}

func (p *Policy) granted(a Access) bool {
	g := p.grants()
	g.mu.Lock()
	defer g.mu.Unlock()
	for scope := range g.fs[a.Kind] {
		if pathWithin(scope, a.Scope) {
			return true
		}
	}
	return false
}

// ExternalAccess returns the filesystem access a tool call needs outside the
// workspace, if any. Symbolic links are resolved first.
func (p *Policy) ExternalAccess(tc api.ToolCall) (access Access, outside bool, err error) {
	var args struct {
		Path       string `json:"path"`
		WorkingDir string `json:"working_dir"`
	}
	kind, isDir := AccessRead, false
	switch tc.Function.Name {
	case "read_file", "get_diagnostics":
	case "list_directory", "find_files", "grep_files":
		isDir = true
	case "write_file", "search_and_replace", "multi_edit", "replace_range":
		kind = AccessWrite
	case "execute_command":
		// The sandbox makes the working directory writable.
		kind, isDir = AccessWrite, true
	default:
		return Access{}, false, nil
	}
	if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
		return Access{}, false, err
	}
	target := args.Path
	if tc.Function.Name == "execute_command" {
		target = args.WorkingDir
	}
	if strings.TrimSpace(target) == "" {
		if isDir {
			return Access{}, false, nil // the workspace itself
		}
		return Access{}, false, fmt.Errorf("empty path")
	}

	abs, err := filepath.Abs(target)
	if err != nil {
		return Access{}, false, err
	}
	abs = resolveLinks(abs)
	p.mu.Lock()
	workspace := p.workspace
	p.mu.Unlock()
	if pathWithin(resolveLinks(workspace), abs) {
		return Access{}, false, nil
	}
	scope := abs
	if !isDir {
		scope = filepath.Dir(abs)
	}
	return Access{Kind: kind, Path: abs, Scope: scope}, true, nil
}

// resolveLinks resolves symbolic links in the part of the path that exists.
func resolveLinks(p string) string {
	p = filepath.Clean(p)
	rest := ""
	for dir := p; ; {
		if real, err := filepath.EvalSymlinks(dir); err == nil {
			return filepath.Join(real, rest)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return p
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

func touchesGitDir(tc api.ToolCall) bool {
	var args struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(tc.Function.Arguments), &args) != nil {
		return true
	}
	abs, err := filepath.Abs(args.Path)
	if err != nil {
		return true
	}
	for _, part := range strings.Split(filepath.ToSlash(resolveLinks(abs)), "/") {
		if strings.EqualFold(part, ".git") {
			return true
		}
	}
	return false
}

func pathWithin(base, target string) bool {
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(target))
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

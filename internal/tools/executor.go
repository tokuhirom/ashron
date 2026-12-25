package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

// ToolSource provides tools that are not built in, i.e. those of MCP servers.
type ToolSource interface {
	Tools(ctx context.Context) []api.Tool
	Has(name string) bool
	Call(ctx context.Context, name string, args json.RawMessage) (string, []api.Image, error)
}

var fileEditTools = map[string]bool{
	"write_file":         true,
	"search_and_replace": true,
	"multi_edit":         true,
	"replace_range":      true,
}

// IsEditTool reports whether the tool modifies files directly.
func IsEditTool(name string) bool { return fileEditTools[name] }

var editMu sync.Mutex

// Executor handles tool execution
type Executor struct {
	config         *config.ToolsConfig
	toolInfoByName map[string]ToolInfo
	ResultStore    *ResultStore
	external       ToolSource
}

// NewExecutor creates a new tool executor. external may be nil.
func NewExecutor(cfg *config.ToolsConfig, store *ResultStore, external ToolSource) *Executor {
	toolInfoByName := make(map[string]ToolInfo)
	for _, tool := range GetAllTools() {
		toolInfoByName[tool.Name] = tool
	}

	return &Executor{
		config:         cfg,
		toolInfoByName: toolInfoByName,
		ResultStore:    store,
		external:       external,
	}
}

// Tools returns the definitions of every available tool. It may wait for MCP
// servers that are still starting.
func (e *Executor) Tools(ctx context.Context) []api.Tool {
	defs := GetBuiltinTools()
	if e.config.WebSearch == nil {
		defs = slices.DeleteFunc(defs, func(t api.Tool) bool { return t.Function.Name == "web_search" })
	}
	if e.external != nil {
		defs = append(defs, e.external.Tools(ctx)...)
	}
	return defs
}

// Execute runs a tool call, stores its full output for get_tool_result, and
// returns the result. Cancelling ctx stops long-running tools.
func (e *Executor) Execute(ctx context.Context, toolCall api.ToolCall) api.ToolResult {
	name, args := toolCall.Function.Name, toolCall.Function.Arguments
	slog.Info("Executing tool", slog.String("tool", name), slog.String("id", toolCall.ID))

	if err := ctx.Err(); err != nil {
		return errorResult(toolCall.ID, err)
	}
	if !json.Valid([]byte(args)) {
		return errorResult(toolCall.ID, errors.New("the arguments are not valid JSON. If they were cut off by the output limit, split the work into several smaller calls"))
	}
	if name == "get_tool_result" {
		return e.executeGetToolResult(toolCall)
	}

	if fileEditTools[name] {
		// Subagents may edit at the same time, and an edit is a read followed by
		// a write.
		editMu.Lock()
		defer editMu.Unlock()
	}

	var result api.ToolResult
	if name == AskUserTool {
		return errorResult(toolCall.ID, errors.New("nobody can answer questions here"))
	}
	if tool, ok := e.toolInfoByName[name]; ok {
		if tool.ctxCallback != nil {
			result = tool.ctxCallback(ctx, e.config, toolCall.ID, args)
		} else {
			result = tool.callback(e.config, toolCall.ID, args)
		}
	} else if e.external != nil && e.external.Has(name) {
		out, images, err := e.external.Call(ctx, name, json.RawMessage(args))
		result = api.ToolResult{ToolCallID: toolCall.ID, Output: out, Images: images, Error: err}
		if err != nil {
			result.Output = "Error: " + err.Error()
		}
	} else {
		return errorResult(toolCall.ID, fmt.Errorf("unknown tool %q", name))
	}

	if fileEditTools[name] && result.Error == nil {
		if note := formatEdited(ctx, e.config, args); note != "" {
			result.Output += "\n" + note
		}
	}

	if e.ResultStore != nil {
		e.ResultStore.Store(toolCall.ID, result.Output)
	}
	return result
}

func (e *Executor) executeGetToolResult(toolCall api.ToolCall) api.ToolResult {
	var args struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(toolCall.Function.Arguments), &args); err != nil || args.ID == "" {
		return errorResult(toolCall.ID, errors.New("missing or invalid 'id' argument"))
	}
	if e.ResultStore != nil {
		if content, ok := e.ResultStore.Get(args.ID); ok {
			return api.ToolResult{ToolCallID: toolCall.ID, Output: content}
		}
	}
	return errorResult(toolCall.ID, fmt.Errorf("no result stored for id %q; run the original tool again", args.ID))
}

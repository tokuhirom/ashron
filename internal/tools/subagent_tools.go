package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/subagent"
)

type SpawnSubagentArgs struct {
	Prompt string `json:"prompt"`
	Agent  string `json:"agent,omitempty"`
}

type SubagentIDArgs struct {
	ID string `json:"id"`
}

type SendSubagentInputArgs struct {
	ID    string `json:"id"`
	Input string `json:"input"`
}

type WaitSubagentArgs struct {
	ID             string   `json:"id,omitempty"`
	IDs            []string `json:"ids,omitempty"`
	TimeoutSeconds int      `json:"timeout_seconds,omitempty"`
}

func SpawnSubagent(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	result := api.ToolResult{ToolCallID: toolCallID}
	mgr := getSubagentManager()
	if mgr == nil {
		result.Error = fmt.Errorf("subagent runtime is not configured")
		result.Output = "Error: subagent runtime is not configured"
		return result
	}

	var args SpawnSubagentArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: invalid arguments - %v", err)
		return result
	}

	def, err := subagent.Find(args.Agent)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	id, err := mgr.Spawn(def, args.Prompt)
	if err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: %v", err)
		return result
	}
	result.Output = fmt.Sprintf(`{"id":"%s","status":"running"}`, id)
	return result
}

func SendSubagentInput(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	result := api.ToolResult{ToolCallID: toolCallID}
	mgr := getSubagentManager()
	if mgr == nil {
		result.Error = fmt.Errorf("subagent runtime is not configured")
		result.Output = "Error: subagent runtime is not configured"
		return result
	}

	var args SendSubagentInputArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: invalid arguments - %v", err)
		return result
	}

	if err := mgr.SendInput(args.ID, args.Input); err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: %v", err)
		return result
	}
	result.Output = fmt.Sprintf(`{"id":"%s","status":"running"}`, args.ID)
	return result
}

func WaitSubagent(ctx context.Context, _ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	result := api.ToolResult{ToolCallID: toolCallID}
	mgr := getSubagentManager()
	if mgr == nil {
		result.Error = fmt.Errorf("subagent runtime is not configured")
		result.Output = "Error: subagent runtime is not configured"
		return result
	}

	var args WaitSubagentArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: invalid arguments - %v", err)
		return result
	}
	timeout := time.Duration(args.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	ids := args.IDs
	if args.ID != "" {
		ids = append([]string{args.ID}, ids...)
	}
	if len(ids) == 0 {
		return errorResult(toolCallID, errors.New("ids is required"))
	}

	deadline := time.Now().Add(timeout)
	payloads := make([]map[string]any, len(ids))
	for i, id := range ids {
		// The rest are still worth a look when the time is up.
		snap, timedOut, err := mgr.WaitContext(ctx, id, max(time.Until(deadline), time.Millisecond))
		if err != nil {
			return errorResult(toolCallID, err)
		}
		payloads[i] = waitPayload(snap, timedOut)
	}
	var b []byte
	if len(args.IDs) == 0 {
		b, _ = json.Marshal(payloads[0])
	} else {
		b, _ = json.Marshal(payloads)
	}
	result.Output = string(b)
	return result
}

func waitPayload(snap subagent.AgentSnapshot, timedOut bool) map[string]any {
	return map[string]any{
		"id":         snap.ID,
		"status":     snap.Status,
		"timed_out":  timedOut,
		"output":     snap.LastOutput,
		"error":      snap.LastError,
		"created_at": snap.CreatedAt,
		"updated_at": snap.UpdatedAt,
	}
}

func ListSubagents(_ *config.ToolsConfig, toolCallID string, _ string) api.ToolResult {
	result := api.ToolResult{ToolCallID: toolCallID}
	mgr := getSubagentManager()
	if mgr == nil {
		result.Error = fmt.Errorf("subagent runtime is not configured")
		result.Output = "Error: subagent runtime is not configured"
		return result
	}
	b, err := json.Marshal(mgr.List())
	if err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: %v", err)
		return result
	}
	result.Output = string(b)
	return result
}

func GetSubagentLogTool(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	result := api.ToolResult{ToolCallID: toolCallID}
	mgr := getSubagentManager()
	if mgr == nil {
		result.Error = fmt.Errorf("subagent runtime is not configured")
		result.Output = "Error: subagent runtime is not configured"
		return result
	}

	var args SubagentIDArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: invalid arguments - %v", err)
		return result
	}

	log, err := mgr.GetLog(args.ID)
	if err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: %v", err)
		return result
	}
	if log == "" {
		result.Output = "(no output yet)"
	} else {
		result.Output = log
	}
	return result
}

func CloseSubagent(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	result := api.ToolResult{ToolCallID: toolCallID}
	mgr := getSubagentManager()
	if mgr == nil {
		result.Error = fmt.Errorf("subagent runtime is not configured")
		result.Output = "Error: subagent runtime is not configured"
		return result
	}

	var args SubagentIDArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: invalid arguments - %v", err)
		return result
	}

	if err := mgr.Close(args.ID); err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: %v", err)
		return result
	}
	result.Output = fmt.Sprintf(`{"id":"%s","closed":true}`, args.ID)
	return result
}

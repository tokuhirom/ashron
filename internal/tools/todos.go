package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

// Todo is one step of the plan the model keeps for the current task.
type Todo struct {
	Content string `json:"content"`
	Status  string `json:"status"` // pending, in_progress or completed
}

// todosKey is the scratchpad entry that holds the list, so that it survives
// context compaction.
const todosKey = "todo_list"

// ParseTodos reads the arguments of an update_todos call.
func ParseTodos(argsJSON string) ([]Todo, error) {
	var args struct {
		Todos []Todo `json:"todos"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return nil, fmt.Errorf("invalid arguments: %w", err)
	}
	for i, t := range args.Todos {
		if strings.TrimSpace(t.Content) == "" {
			return nil, fmt.Errorf("todo %d has no content", i+1)
		}
		switch t.Status {
		case "":
			args.Todos[i].Status = "pending"
		case "pending", "in_progress", "completed":
		default:
			return nil, fmt.Errorf("todo %d has unknown status %q; use pending, in_progress or completed", i+1, t.Status)
		}
	}
	return args.Todos, nil
}

// FormatTodo renders a todo as one line.
func FormatTodo(t Todo) string {
	mark := map[string]string{"in_progress": "[>]", "completed": "[x]"}[t.Status]
	if mark == "" {
		mark = "[ ]"
	}
	return mark + " " + strings.Join(strings.Fields(t.Content), " ")
}

// UpdateTodos replaces the todo list.
func UpdateTodos(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	todos, err := ParseTodos(argsJSON)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	sp := getScratchpad()
	if sp == nil {
		return errorResult(toolCallID, errors.New("the todo list is not available"))
	}
	if len(todos) == 0 {
		sp.Delete(todosKey)
		return api.ToolResult{ToolCallID: toolCallID, Output: "The todo list is empty."}
	}
	open := 0
	lines := make([]string, len(todos))
	for i, t := range todos {
		lines[i] = FormatTodo(t)
		if t.Status != "completed" {
			open++
		}
	}
	sp.Set(todosKey, strings.Join(lines, "\n"))
	return api.ToolResult{ToolCallID: toolCallID, Output: fmt.Sprintf("Saved %d todos, %d of them open.", len(todos), open)}
}

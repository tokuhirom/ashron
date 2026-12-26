package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/thread"
)

// MergeThreadTool changes the files of the user, unlike the other thread tools.
const MergeThreadTool = "merge_thread"

var threadTools = map[string]bool{
	"start_thread": true, "message_thread": true, "read_thread": true, "list_threads": true,
	"stop_thread": true, "close_thread": true, MergeThreadTool: true,
}

// IsThreadTool reports whether the tool belongs to the orchestrator.
func IsThreadTool(name string) bool { return threadTools[name] }

var threadManager atomic.Pointer[thread.Manager]

// ConfigureThreads sets the manager that the thread tools work with. It is nil
// unless the orchestrator is on.
func ConfigureThreads(m *thread.Manager) { threadManager.Store(m) }

type StartThreadArgs struct {
	Title  string `json:"title"`
	Prompt string `json:"prompt"`
	Agent  string `json:"agent,omitempty"`
}

type ThreadArgs struct {
	ID      string `json:"id"`
	Message string `json:"message,omitempty"` // for message_thread
	Log     bool   `json:"log,omitempty"`     // for read_thread
}

// ParseThreadArgs parses the arguments of a tool that works on one thread.
func ParseThreadArgs(argsJSON string) (ThreadArgs, error) {
	var args ThreadArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return args, fmt.Errorf("invalid arguments: %w", err)
	}
	return args, nil
}

func StartThread(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	m := threadManager.Load()
	if m == nil {
		return errorResult(toolCallID, errNoThreads)
	}
	var args StartThreadArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return errorResult(toolCallID, fmt.Errorf("invalid arguments: %w", err))
	}
	t, dirty, err := m.Start(args.Title, args.Prompt, args.Agent)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	out := fmt.Sprintf("Started %s on the branch %s. You will be told when it has finished.", t.ID, t.Branch)
	if dirty {
		out += "\nNote: the user has uncommitted changes. The thread started from the last commit and does not see them."
	}
	return api.ToolResult{ToolCallID: toolCallID, Output: out}
}

var errNoThreads = errors.New("the orchestrator is off")

// threadTool wraps a tool that works on one existing thread.
func threadTool(f func(*thread.Manager, ThreadArgs) (string, error)) func(*config.ToolsConfig, string, string) api.ToolResult {
	return func(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
		m := threadManager.Load()
		if m == nil {
			return errorResult(toolCallID, errNoThreads)
		}
		args, err := ParseThreadArgs(argsJSON)
		if err != nil {
			return errorResult(toolCallID, err)
		}
		out, err := f(m, args)
		if err != nil {
			return errorResult(toolCallID, err)
		}
		return api.ToolResult{ToolCallID: toolCallID, Output: out}
	}
}

func messageThread(m *thread.Manager, args ThreadArgs) (string, error) {
	queued, err := m.Send(args.ID, args.Message)
	if err != nil {
		return "", err
	}
	if queued {
		return args.ID + " is working and receives the message before its next step.", nil
	}
	return args.ID + " has started to work on the message. You will be told when it has finished.", nil
}

func readThread(m *thread.Manager, args ThreadArgs) (string, error) {
	t, err := m.Get(args.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s\nStatus: %s\nBranch: %s\n", t.ID, t.Title, t.Status, t.Branch)
	if t.Error != "" {
		fmt.Fprintf(&b, "Error: %s\n", t.Error)
	}
	if t.Status != thread.StatusRunning {
		m.MarkRead(t.ID)
		report := t.Report
		if report == "" {
			report = "(none)"
		}
		fmt.Fprintf(&b, "\nReport:\n%s\n", report)
	} else if !args.Log {
		fmt.Fprintf(&b, "\nIt has not finished. Latest activity: %s\n", t.Activity)
	}
	if stat, err := m.Diff(t.ID, true); err != nil {
		fmt.Fprintf(&b, "\nThe changes could not be determined: %v\n", err)
	} else if stat == "" {
		b.WriteString("\nNo committed changes that are not merged.\n")
	} else {
		fmt.Fprintf(&b, "\nCommitted changes that are not merged (git diff HEAD...%s):\n%s", t.Branch, stat)
	}
	if args.Log {
		log, err := m.Log(t.ID)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "\nEnd of the log:\n%s\n", log[max(0, len(log)-8000):])
	}
	return strings.ToValidUTF8(b.String(), ""), nil
}

func listThreads(m *thread.Manager, _ ThreadArgs) (string, error) {
	threads := m.List()
	if len(threads) == 0 {
		return "There are no threads.", nil
	}
	b, err := json.Marshal(threads)
	return string(b), err
}

func stopThread(m *thread.Manager, args ThreadArgs) (string, error) {
	if err := m.Stop(args.ID); err != nil {
		return "", err
	}
	m.MarkRead(args.ID)
	return "Stopped " + args.ID + ". message_thread lets it continue.", nil
}

func mergeThread(m *thread.Manager, args ThreadArgs) (string, error) { return m.Merge(args.ID) }
func closeThread(m *thread.Manager, args ThreadArgs) (string, error) { return m.Close(args.ID) }

func threadToolInfos() []ToolInfo {
	id := api.FunctionProperty{Type: "string", Description: "Thread ID, e.g. thread-1"}
	onlyID := api.FunctionParameters{Type: "object", Properties: map[string]api.FunctionProperty{"id": id}, Required: []string{"id"}}
	return []ToolInfo{
		{
			Name:        "start_thread",
			Description: "Start a thread: an agent that works in the background in its own copy of the repository, on its own branch, starting from the last commit. It knows nothing about this conversation, so the prompt must contain everything it needs. The call returns at once.",
			Parameters: api.FunctionParameters{
				Type: "object",
				Properties: map[string]api.FunctionProperty{
					"title":  {Type: "string", Description: "What the thread does, in a few words. It becomes the commit message"},
					"prompt": {Type: "string", Description: "The complete task: the goal, relevant paths, constraints, how to verify it and what to report"},
					"agent":  {Type: "string", Description: "Kind of agent from the system prompt (optional; the default can edit files)"},
				},
				Required: []string{"title", "prompt"},
			},
			callback: StartThread,
		},
		{
			Name:        "message_thread",
			Description: "Send a message to a thread: further instructions, an answer to its question or a correction. It keeps its conversation and its files. A running thread receives the message before its next step, any other one starts to work again.",
			Parameters: api.FunctionParameters{
				Type:       "object",
				Properties: map[string]api.FunctionProperty{"id": id, "message": {Type: "string", Description: "The message"}},
				Required:   []string{"id", "message"},
			},
			callback: threadTool(messageThread),
		},
		{
			Name:        "read_thread",
			Description: "Return the status and the last report of a thread, and which files it has changed.",
			Parameters: api.FunctionParameters{
				Type:       "object",
				Properties: map[string]api.FunctionProperty{"id": id, "log": {Type: "boolean", Description: "Also return the end of its log, to find out what went wrong (default: false)"}},
				Required:   []string{"id"},
			},
			callback: threadTool(readThread),
		},
		{
			Name:        "list_threads",
			Description: "List the threads with their status.",
			Parameters:  api.FunctionParameters{Type: "object", Properties: map[string]api.FunctionProperty{}, Required: []string{}},
			callback:    threadTool(listThreads),
		},
		{
			Name:        "stop_thread",
			Description: "Stop a running thread. It keeps its conversation and its changes.",
			Parameters:  onlyID,
			callback:    threadTool(stopThread),
		},
		{
			Name:        MergeThreadTool,
			Description: "Merge the changes of a finished thread into the branch that the user has checked out. The user is asked first. If there are conflicts, nothing is merged, and the thread is told to resolve them.",
			Parameters:  onlyID,
			callback:    threadTool(mergeThread),
		},
		{
			Name:        "close_thread",
			Description: "Remove a thread that is no longer needed, with its working directory. Its branch is kept if it has unmerged changes.",
			Parameters:  onlyID,
			callback:    threadTool(closeThread),
		},
	}
}

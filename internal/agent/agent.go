// Package agent contains the agent itself: the conversation loop, the system
// prompt and the approval policy. The TUI, the non-interactive mode, the ACP
// server and subagents are all front ends to it.
package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	contextmgr "github.com/tokuhirom/ashron/internal/context"
	"github.com/tokuhirom/ashron/internal/tools"
)

const (
	// maxStreamAttempts bounds how often a reply that broke off is requested again.
	maxStreamAttempts = 3

	subagentMaxTurns = 50
)

// Agent bundles what is needed to run a conversation.
type Agent struct {
	Client     *api.Client
	Context    *contextmgr.Manager
	MaxTokens  int // context window size
	Exec       *tools.Executor
	Policy     *Policy
	Scratchpad *tools.Scratchpad

	// MaxTurns ends Run after this many model requests. 0 means no limit.
	MaxTurns int
	// ToolFilter restricts the available tools if set.
	ToolFilter func(name string) bool
}

// New creates an agent for the given model.
func New(client *api.Client, ctxCfg *config.ContextConfig, exec *tools.Executor, policy *Policy, scratchpad *tools.Scratchpad) *Agent {
	return &Agent{
		Client:     client,
		Context:    contextmgr.NewManager(ctxCfg),
		MaxTokens:  ctxCfg.MaxTokens,
		Exec:       exec,
		Policy:     policy,
		Scratchpad: scratchpad,
	}
}

// WithModel returns a copy that uses another model.
func (a *Agent) WithModel(client *api.Client, ctxCfg *config.ContextConfig) *Agent {
	b := *a
	b.Client, b.Context, b.MaxTokens = client, contextmgr.NewManager(ctxCfg), ctxCfg.MaxTokens
	return &b
}

// Events are optional callbacks. They run on the goroutine of the agent.
type Events struct {
	Text       func(string) // visible text as it arrives
	TextReset  func()       // the text of this turn is void, because the reply is requested again
	Status     func(string) // what the agent is doing, for a progress display
	Notice     func(string) // something the user should know
	Completion func(*api.Completion)
	ToolStart  func(api.ToolCall)
	ToolEnd    func(api.ToolCall, api.ToolResult)

	// Approve asks the user about a call that is not approved automatically.
	// Without it such calls are rejected.
	Approve func(context.Context, api.ToolCall) (bool, error)
}

func (e *Events) status(s string) {
	if e.Status != nil {
		e.Status(s)
	}
}

func (e *Events) notice(s string) {
	slog.Info("Agent notice", slog.String("text", s))
	if e.Notice != nil {
		e.Notice(s)
	}
}

// Tools returns the tools offered to the model.
func (a *Agent) Tools(ctx context.Context) []api.Tool {
	defs := a.Exec.Tools(ctx)
	if a.ToolFilter == nil {
		return defs
	}
	return slices.DeleteFunc(defs, func(t api.Tool) bool { return !a.ToolFilter(t.Function.Name) })
}

// Turn requests one reply from the model. It returns the conversation, which
// may have been compacted, with the reply appended. messages is not modified.
func (a *Agent) Turn(ctx context.Context, messages []api.Message, ev Events) ([]api.Message, *api.Completion, error) {
	ev.status("Preparing tools") // the first call waits for the MCP servers
	defs := a.Tools(ctx)
	a.Context.SetTools(defs)
	messages, err := a.fitContext(ctx, slices.Clone(messages), ev)
	if err != nil {
		return messages, nil, err
	}
	ev.status("Waiting for model")

	compacted := false
	for attempt := 1; ; attempt++ {
		completion, err := a.request(ctx, messages, defs, ev)
		if err == nil {
			messages = append(messages, completion.Message)
			if completion.Truncated() {
				ev.notice("The reply was cut off by the output token limit (see max_output_tokens).")
			}
			return messages, completion, nil
		}
		if ctx.Err() != nil {
			return messages, nil, ctx.Err()
		}
		if ev.TextReset != nil {
			ev.TextReset()
		}
		switch {
		case api.IsContextLengthExceeded(err) && !compacted:
			compacted = true
			ev.notice("The conversation is too long for the model. Compacting it; set context.max_tokens to the model's real context window to avoid this.")
			var cerr error
			if messages, cerr = a.Compact(ctx, messages); cerr != nil {
				return messages, nil, errors.Join(err, cerr)
			}
		case errors.Is(err, api.ErrStreamInterrupted) || api.IsRetryable(err):
			if attempt >= maxStreamAttempts {
				return messages, nil, err
			}
			ev.notice(fmt.Sprintf("The reply broke off (%v). Asking again.", err))
		default:
			return messages, nil, err
		}
	}
}

func (a *Agent) request(ctx context.Context, messages []api.Message, defs []api.Tool, ev Events) (*api.Completion, error) {
	// Collect may return before the stream ended; this releases the connection.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := a.Client.StreamChatCompletionWithTools(ctx, messages, defs)
	if err != nil {
		return nil, err
	}
	return api.Collect(stream, ev.Text)
}

// fitContext shortens the conversation when it approaches the context window:
// first by dropping old tool output, then by summarizing.
func (a *Agent) fitContext(ctx context.Context, messages []api.Message, ev Events) ([]api.Message, error) {
	level := a.Context.CompactionLevel(messages)
	if level == contextmgr.CompactionNone {
		return messages, nil
	}
	before := a.Context.GetTokenUsage(messages)
	messages = a.Context.Prune(messages)
	if a.Context.CompactionLevel(messages) == contextmgr.CompactionNone {
		return messages, nil
	}
	if level == contextmgr.CompactionPrune && a.Context.CompactionLevel(messages) == contextmgr.CompactionPrune {
		return messages, nil // below the summarization threshold
	}

	ev.status("Compacting context")
	compacted, err := a.Compact(ctx, messages)
	if err != nil {
		if ctx.Err() != nil {
			return messages, ctx.Err()
		}
		// Not fatal: the estimate is rough, so the request may still fit.
		ev.notice(fmt.Sprintf("Could not summarize the conversation: %v", err))
		return messages, nil
	}
	ev.notice(fmt.Sprintf("Context compacted: ~%dk → ~%dk tokens", before/1000, a.Context.GetTokenUsage(compacted)/1000))
	return compacted, nil
}

// Compact replaces the conversation with a summary and the most recent messages.
func (a *Agent) Compact(ctx context.Context, messages []api.Message) ([]api.Message, error) {
	pruned := a.Context.Prune(messages)
	summary, err := a.Client.Summarize(ctx, pruned)
	if err != nil {
		return messages, err
	}
	notes := ""
	if a.Scratchpad != nil {
		notes = a.Scratchpad.Snapshot()
	}
	return a.Context.BuildCompacted(summary, pruned, notes), nil
}

// RunTool executes an approved tool call and returns the result along with the
// message that reports it to the model.
func (a *Agent) RunTool(ctx context.Context, tc api.ToolCall) (api.ToolResult, api.Message) {
	name := tc.Function.Name
	if a.ToolFilter != nil && !a.ToolFilter(name) {
		return rejected(tc, "this tool is not available")
	}
	if reason := a.Policy.Denied(tc); reason != "" {
		return rejected(tc, reason)
	}
	result := a.Exec.Execute(ctx, tc)
	return result, api.NewToolMessage(tc.ID, tools.FitToolResult(name, result.Output, a.MaxTokens))
}

// RejectTool returns the result of a tool call that the user did not approve.
func RejectTool(tc api.ToolCall) (api.ToolResult, api.Message) {
	return rejected(tc, "the user rejected this tool call. Don't retry it or work around it")
}

func rejected(tc api.ToolCall, reason string) (api.ToolResult, api.Message) {
	out := "Not executed: " + reason
	return api.ToolResult{ToolCallID: tc.ID, Output: out, Error: errors.New(reason)}, api.NewToolMessage(tc.ID, out)
}

// ErrMaxTurns is returned by Run when MaxTurns is reached.
var ErrMaxTurns = errors.New("reached the maximum number of turns")

// Run works on the conversation until the model stops calling tools. It always
// returns the conversation so far, with every tool call answered.
func (a *Agent) Run(ctx context.Context, messages []api.Message, ev Events) ([]api.Message, error) {
	for turn := 1; ; turn++ {
		if a.MaxTurns > 0 && turn > a.MaxTurns {
			return messages, ErrMaxTurns
		}
		next, completion, err := a.Turn(ctx, messages, ev)
		messages = next
		if err != nil {
			return messages, err
		}
		if ev.Completion != nil {
			ev.Completion(completion)
		}
		if len(completion.Message.ToolCalls) == 0 {
			return messages, nil
		}

		for _, tc := range completion.Message.ToolCalls {
			result, msg, err := a.approveAndRun(ctx, tc, ev)
			if ctx.Err() != nil {
				if msg.Role != "" {
					messages = append(messages, msg)
				}
				return api.RepairToolPairs(messages), ctx.Err()
			}
			if err != nil {
				return api.RepairToolPairs(messages), err
			}
			messages = append(messages, msg)
			if ev.ToolEnd != nil {
				ev.ToolEnd(tc, result)
			}
		}
	}
}

func (a *Agent) approveAndRun(ctx context.Context, tc api.ToolCall, ev Events) (api.ToolResult, api.Message, error) {
	if ctx.Err() != nil {
		return api.ToolResult{}, api.Message{}, ctx.Err()
	}
	if a.Policy.Denied(tc) == "" && !a.Policy.AutoApproved(tc) {
		if ev.Approve == nil {
			result, msg := rejected(tc, "it needs approval, and nobody can approve it here")
			return result, msg, nil
		}
		ok, err := ev.Approve(ctx, tc)
		if err != nil {
			return api.ToolResult{}, api.Message{}, err
		}
		if !ok {
			result, msg := RejectTool(tc)
			return result, msg, nil
		}
	}
	if ev.ToolStart != nil {
		ev.ToolStart(tc)
	}
	result, msg := a.RunTool(ctx, tc)
	return result, msg, nil
}

// subagentExcluded lists tools that subagents do not get, in addition to edits.
var subagentExcluded = map[string]bool{
	"spawn_subagent": true, "send_subagent_input": true, "wait_subagent": true,
	"list_subagents": true, "get_subagent_log": true, "close_subagent": true,
	"memory_write": true, "scratchpad_write": true, "scratchpad_read": true,
}

// SubagentRunner returns the function that runs subagents with this agent's
// model and policy. Calls that would need approval are rejected.
func (a *Agent) SubagentRunner(cfg *config.ToolsConfig) func(context.Context, []api.Message, func(string)) ([]api.Message, error) {
	sub := *a
	sub.Scratchpad = nil
	sub.MaxTurns = subagentMaxTurns
	sub.ToolFilter = func(name string) bool { return !editTools[name] && !subagentExcluded[name] }

	return func(ctx context.Context, messages []api.Message, onText func(string)) ([]api.Message, error) {
		if len(messages) == 0 || messages[0].Role != "system" {
			messages = append([]api.Message{api.NewSystemMessage(subagentSystemPrompt(cfg))}, messages...)
		}
		return sub.Run(ctx, messages, Events{
			Text: onText,
			ToolStart: func(tc api.ToolCall) {
				onText(fmt.Sprintf("\n[%s %s]\n", tc.Function.Name, tc.Function.Arguments))
			},
		})
	}
}

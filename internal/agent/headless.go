package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
)

// JSONEvent is one line of the output of RunHeadlessJSON. Type is one of
// message, tool_start, tool_end, notice, result and error.
type JSONEvent struct {
	Type string `json:"type"`
	// Text is the content of a message, notice, result or error, or the output of
	// a tool.
	Text string `json:"text,omitempty"`
	// ID, Tool and Arguments describe a tool call.
	ID        string          `json:"id,omitempty"`
	Tool      string          `json:"tool,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Failed    bool            `json:"failed,omitempty"`
	// Session and Usage come with the result or error.
	Session string     `json:"session,omitempty"`
	Usage   *api.Usage `json:"usage,omitempty"`
}

// RunHeadlessJSON is RunHeadless for programs: it writes one JSON object per
// line to stdout. The last one is a result or an error.
func (a *Agent) RunHeadlessJSON(ctx context.Context, messages []api.Message, session string, stdout io.Writer) ([]api.Message, error) {
	enc := json.NewEncoder(stdout)
	enc.SetEscapeHTML(false)
	var writeErr error
	emit := func(ev JSONEvent) {
		if err := enc.Encode(ev); err != nil && writeErr == nil {
			writeErr = err
		}
	}
	var usage api.Usage

	messages, err := a.Run(ctx, messages, Events{
		Notice: func(s string) { emit(JSONEvent{Type: "notice", Text: s}) },
		Completion: func(c *api.Completion) {
			if u := c.Usage; u != nil {
				usage.PromptTokens += u.PromptTokens
				usage.CompletionTokens += u.CompletionTokens
				usage.TotalTokens += u.TotalTokens
			}
			if len(c.Message.ToolCalls) > 0 && strings.TrimSpace(c.Message.Content) != "" {
				emit(JSONEvent{Type: "message", Text: c.Message.Content})
			}
		},
		ToolStart: func(tc api.ToolCall) {
			ev := JSONEvent{Type: "tool_start", ID: tc.ID, Tool: tc.Function.Name}
			if json.Valid([]byte(tc.Function.Arguments)) {
				ev.Arguments = json.RawMessage(tc.Function.Arguments)
			}
			emit(ev)
		},
		ToolEnd: func(tc api.ToolCall, res api.ToolResult) {
			emit(JSONEvent{Type: "tool_end", ID: tc.ID, Tool: tc.Function.Name, Text: res.Output, Failed: res.Error != nil})
		},
	})
	answer := ""
	if err == nil {
		answer, err = finalAnswer(messages)
	}
	last := JSONEvent{Type: "result", Text: answer, Session: session, Usage: &usage}
	if err != nil {
		last.Type, last.Text = "error", err.Error()
	}
	emit(last)
	return messages, errors.Join(err, writeErr)
}

// RunHeadless runs one prompt without a user at hand. The final answer goes to
// stdout and progress to stderr. Calls that need approval are rejected.
func (a *Agent) RunHeadless(ctx context.Context, messages []api.Message, stdout, stderr io.Writer) ([]api.Message, error) {
	progress := func(format string, args ...any) { _, _ = fmt.Fprintf(stderr, format+"\n", args...) }

	messages, err := a.Run(ctx, messages, Events{
		Notice: func(s string) { progress("! %s", s) },
		Completion: func(c *api.Completion) {
			if len(c.Message.ToolCalls) > 0 && strings.TrimSpace(c.Message.Content) != "" {
				progress("%s", strings.TrimSpace(c.Message.Content))
			}
		},
		ToolStart: func(tc api.ToolCall) {
			progress("• %s %s", tc.Function.Name, oneLine(tc.Function.Arguments, 200))
		},
		ToolEnd: func(tc api.ToolCall, res api.ToolResult) {
			if res.Error != nil {
				progress("  ✗ %s: %s", tc.Function.Name, oneLine(res.Output, 300))
			}
		},
	})
	if err != nil {
		return messages, err
	}
	answer, err := finalAnswer(messages)
	if err != nil {
		return messages, err
	}
	_, err = fmt.Fprintln(stdout, answer)
	return messages, err
}

func finalAnswer(messages []api.Message) (string, error) {
	if n := len(messages); n > 0 && messages[n-1].Role == "assistant" {
		if answer := strings.TrimSpace(messages[n-1].Content); answer != "" {
			return answer, nil
		}
	}
	return "", errors.New("the model returned an empty reply")
}

func oneLine(s string, limit int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return string(r)
}

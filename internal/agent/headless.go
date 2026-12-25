package agent

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
)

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
	answer := ""
	if n := len(messages); n > 0 && messages[n-1].Role == "assistant" {
		answer = strings.TrimSpace(messages[n-1].Content)
	}
	if answer == "" {
		return messages, fmt.Errorf("the model returned an empty reply")
	}
	_, err = fmt.Fprintln(stdout, answer)
	return messages, err
}

func oneLine(s string, limit int) string {
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > limit {
		return string(r[:limit]) + "…"
	}
	return string(r)
}

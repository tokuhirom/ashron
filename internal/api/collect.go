package api

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

// ErrStreamInterrupted reports a stream that ended before the model finished.
// Nothing has been committed at that point, so the request can be retried.
var ErrStreamInterrupted = errors.New("stream ended before the response was complete")

// Completion is one fully received assistant turn.
type Completion struct {
	Message      Message
	Usage        *Usage
	FinishReason string
}

// Truncated reports whether the output token limit cut the response short.
func (c *Completion) Truncated() bool { return c.FinishReason == "length" }

// toolCallAccumulator reassembles one tool call from streaming deltas.
type toolCallAccumulator struct {
	id, typ, name string
	first         string // arguments carried by the delta that opened the call
	rest          strings.Builder
}

// arguments joins the received fragments. Most providers split the JSON across
// deltas, but some (e.g. GLM-4.7) send complete arguments in the opening delta
// and then repeat them, so fall back to whichever part is valid on its own.
func (a *toolCallAccumulator) arguments() string {
	rest := a.rest.String()
	joined := a.first + rest
	if strings.TrimSpace(joined) == "" {
		return "{}"
	}
	for _, candidate := range []string{joined, rest, a.first} {
		if candidate != "" && json.Valid([]byte(candidate)) {
			return candidate
		}
	}
	return joined
}

// Collect drains a stream into a Completion. onText, if non-nil, receives the
// visible answer text (without <think> blocks) as it arrives.
func Collect(stream <-chan StreamEvent, onText func(string)) (*Completion, error) {
	var (
		content   strings.Builder
		reasoning strings.Builder
		filter    thinkingFilter
		calls     []*toolCallAccumulator
		byIndex   = map[int]*toolCallAccumulator{}
		items     []json.RawMessage
		usage     *Usage
		finish    string
	)
	emit := func(s string) {
		if s == "" {
			return
		}
		content.WriteString(s)
		if onText != nil {
			onText(s)
		}
	}

	for ev := range stream {
		if ev.Error != nil {
			// Usage or trailing garbage after the finish marker is not fatal.
			if finish != "" {
				break
			}
			return nil, ev.Error
		}
		if ev.Data == nil {
			continue
		}
		if ev.Data.Usage != nil {
			usage = ev.Data.Usage
		}
		items = append(items, ev.Data.ResponseItems...)
		if len(ev.Data.Choices) == 0 {
			continue
		}
		choice := ev.Data.Choices[0]

		reasoning.WriteString(choice.Delta.ReasoningContent)
		if choice.Delta.Content != "" {
			_, visible := filter.Feed(choice.Delta.Content)
			emit(visible)
		}

		for _, d := range choice.Delta.ToolCalls {
			cur := byIndex[d.Index]
			// Some providers omit the index, so parallel calls all arrive with
			// index 0 and only the ID tells them apart. Others omit the ID.
			opens := cur == nil ||
				(d.ID != "" && cur.id != "" && d.ID != cur.id) ||
				(d.ID == "" && d.Function.Name != "" && json.Valid([]byte(cur.arguments())) && cur.first+cur.rest.String() != "")
			if opens {
				cur = &toolCallAccumulator{id: d.ID, typ: d.Type, name: d.Function.Name, first: d.Function.Arguments}
				calls = append(calls, cur)
				byIndex[d.Index] = cur
				continue
			}
			if cur.id == "" {
				cur.id = d.ID
			}
			if cur.name == "" {
				cur.name = d.Function.Name
			}
			cur.rest.WriteString(d.Function.Arguments)
		}

		if choice.FinishReason != "" {
			finish = choice.FinishReason
			// Keep reading: usage arrives in a separate, later chunk.
		}
	}

	_, tail := filter.Flush()
	emit(tail)

	if finish == "" {
		return nil, ErrStreamInterrupted
	}

	msg := Message{
		Role:             "assistant",
		Content:          strings.TrimLeft(content.String(), "\n"),
		ReasoningContent: reasoning.String(),
		ResponseItems:    items,
	}
	for _, c := range calls {
		if c.name == "" {
			continue
		}
		if c.id == "" {
			c.id = newToolCallID()
		}
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{
			ID:       c.id,
			Type:     "function",
			Function: FunctionCall{Name: c.name, Arguments: c.arguments()},
		})
	}
	return &Completion{Message: msg, Usage: usage, FinishReason: finish}, nil
}

func newToolCallID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "call_" + hex.EncodeToString(b[:])
}

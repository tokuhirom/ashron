package api

import (
	"encoding/json"
	"strings"
)

const (
	missingToolResult = "[no result: the tool call was interrupted before it finished; it may or may not have taken effect]"

	systemReminderOpen  = "<system-reminder>\n"
	systemReminderClose = "\n</system-reminder>"
)

// RepairToolPairs returns a copy of messages in which every assistant tool call
// is directly followed by exactly one matching tool message. Missing results
// (interrupted or denied calls) are filled in and orphaned results are dropped.
// Providers reject the whole request when this invariant is broken, which would
// otherwise make a session unusable after a single cancellation.
func RepairToolPairs(messages []Message) []Message {
	out := make([]Message, 0, len(messages))
	for i := 0; i < len(messages); i++ {
		msg := messages[i]
		if msg.Role == "tool" {
			continue // orphan: paired results are consumed below
		}
		out = append(out, msg)
		if msg.Role != "assistant" || len(msg.ToolCalls) == 0 {
			continue
		}

		results := make(map[string]Message, len(msg.ToolCalls))
		for i+1 < len(messages) && messages[i+1].Role == "tool" {
			i++
			if _, dup := results[messages[i].ToolCallID]; !dup {
				results[messages[i].ToolCallID] = messages[i]
			}
		}
		for _, tc := range msg.ToolCalls {
			if res, ok := results[tc.ID]; ok {
				out = append(out, res)
			} else {
				out = append(out, NewToolMessage(tc.ID, missingToolResult))
			}
		}
	}
	return out
}

// NormalizeMessages converts a stored conversation into one that strict
// OpenAI-compatible servers accept:
//
//   - tool calls and results are paired (see RepairToolPairs)
//   - leading system messages are merged into one, and later ones become user
//     messages, because many chat templates only allow a single leading system
//   - empty assistant messages are dropped
//   - tool call arguments are always valid JSON
//   - reasoning content is only kept for the tool loop in progress
//   - images of tool results follow in a user message, because tool messages
//     can only contain text
//
// The input is never modified.
func NormalizeMessages(messages []Message) []Message {
	lastUser := -1
	for i, m := range messages {
		if m.Role == "user" {
			lastUser = i
		}
	}

	var system []string
	rest := make([]Message, 0, len(messages))
	leading := true
	for i, m := range messages {
		if m.Role == "system" {
			if strings.TrimSpace(m.Content) == "" {
				continue
			}
			if leading {
				system = append(system, m.Content)
			} else {
				rest = append(rest, NewUserMessage(systemReminderOpen+m.Content+systemReminderClose))
			}
			continue
		}
		leading = false

		if m.Role == "assistant" {
			if len(m.ToolCalls) == 0 && strings.TrimSpace(m.Content) == "" {
				continue
			}
			if i < lastUser || len(m.ToolCalls) == 0 {
				m.ReasoningContent = ""
			}
			m.ToolCalls = sanitizeToolCalls(m.ToolCalls)
		}
		rest = append(rest, m)
	}

	out := make([]Message, 0, len(rest)+1)
	if len(system) > 0 {
		out = append(out, NewSystemMessage(strings.Join(system, "\n\n")))
	}
	return append(out, moveToolImages(RepairToolPairs(rest))...)
}

// moveToolImages moves the images of tool results into a user message after the
// results. All results of a turn have to stay together.
func moveToolImages(messages []Message) []Message {
	out := make([]Message, 0, len(messages))
	var images []Image
	flush := func() {
		if len(images) == 0 {
			return
		}
		names := make([]string, len(images))
		for i, img := range images {
			names[i] = img.Name
		}
		msg := NewUserMessage(systemReminderOpen + "Images from the tool results above: " + strings.Join(names, ", ") + systemReminderClose)
		msg.Images, images = images, nil
		out = append(out, msg)
	}
	for _, m := range messages {
		if m.Role != "tool" {
			flush()
		} else {
			images = append(images, m.Images...)
			m.Images = nil
		}
		out = append(out, m)
	}
	flush()
	return out
}

// withoutImages replaces images with a note, for models that only read text.
func withoutImages(messages []Message) []Message {
	out := make([]Message, len(messages))
	for i, m := range messages {
		for _, img := range m.Images {
			m.Content += "\n[image " + img.Name + " not shown: the model does not support images]"
		}
		m.Images = nil
		out[i] = m
	}
	return out
}

func sanitizeToolCalls(calls []ToolCall) []ToolCall {
	if len(calls) == 0 {
		return nil
	}
	out := make([]ToolCall, len(calls))
	for i, tc := range calls {
		tc.Index = 0
		if tc.Type == "" {
			tc.Type = "function"
		}
		if !json.Valid([]byte(tc.Function.Arguments)) {
			tc.Function.Arguments = "{}"
		}
		out[i] = tc
	}
	return out
}

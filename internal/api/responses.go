package api

import (
	"encoding/json"
	"fmt"
)

// This file adapts the OpenAI Responses API to the chat-completions shaped
// types used by the rest of ashron. Recent OpenAI reasoning models reject
// function tools on /v1/chat/completions, so an agent has to use /v1/responses.

type responsesRequest struct {
	Model             string              `json:"model"`
	Instructions      string              `json:"instructions,omitempty"`
	Input             []any               `json:"input"`
	Tools             []responsesTool     `json:"tools,omitempty"`
	ParallelToolCalls *bool               `json:"parallel_tool_calls,omitempty"`
	Reasoning         *responsesReasoning `json:"reasoning,omitempty"`
	MaxOutputTokens   int                 `json:"max_output_tokens,omitempty"`
	Temperature       float32             `json:"temperature,omitempty"`
	TopP              float32             `json:"top_p,omitempty"`
	Include           []string            `json:"include,omitempty"`
	Store             bool                `json:"store"`
	Stream            bool                `json:"stream"`
}

type responsesReasoning struct {
	Effort string `json:"effort,omitempty"`
}

type responsesTool struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Parameters  any    `json:"parameters"`
	Strict      bool   `json:"strict"`
}

type responsesMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"` // a string, or []responsesPart
}

type responsesPart struct {
	Type     string `json:"type"` // "input_text" or "input_image"
	Text     string `json:"text,omitempty"`
	ImageURL string `json:"image_url,omitempty"`
}

type responsesFunctionCall struct {
	Type      string `json:"type"` // "function_call"
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type responsesFunctionOutput struct {
	Type   string `json:"type"` // "function_call_output"
	CallID string `json:"call_id"`
	Output string `json:"output"`
}

// buildResponsesRequest expects normalized messages.
func (c *Client) buildResponsesRequest(messages []Message, tools []Tool) *responsesRequest {
	req := &responsesRequest{
		Model:           c.modelCfg.Model,
		Input:           []any{},
		MaxOutputTokens: c.modelCfg.MaxOutputTokens,
		Temperature:     c.modelCfg.Temperature,
		TopP:            c.modelCfg.TopP,
		// Conversations stay on the user's machine: nothing is stored by the
		// provider, and reasoning is carried across turns in encrypted form.
		Store:   false,
		Include: []string{"reasoning.encrypted_content"},
		Stream:  true,
	}
	if c.modelCfg.ReasoningEffort != "" {
		req.Reasoning = &responsesReasoning{Effort: c.modelCfg.ReasoningEffort}
	}
	for _, t := range tools {
		req.Tools = append(req.Tools, responsesTool{
			Type:        "function",
			Name:        t.Function.Name,
			Description: t.Function.Description,
			Parameters:  t.Function.Parameters,
		})
	}
	if len(tools) > 0 {
		req.ParallelToolCalls = c.modelCfg.ParallelToolCalls
	}

	for _, m := range messages {
		switch m.Role {
		case "system":
			req.Instructions = m.Content
		case "tool":
			req.Input = append(req.Input, responsesFunctionOutput{
				Type: "function_call_output", CallID: m.ToolCallID, Output: m.Content,
			})
		case "assistant":
			if len(m.ResponseItems) > 0 {
				for _, item := range m.ResponseItems {
					req.Input = append(req.Input, item)
				}
				continue
			}
			if m.Content != "" {
				req.Input = append(req.Input, responsesMessage{Role: "assistant", Content: m.Content})
			}
			for _, tc := range m.ToolCalls {
				req.Input = append(req.Input, responsesFunctionCall{
					Type: "function_call", CallID: tc.ID, Name: tc.Function.Name, Arguments: tc.Function.Arguments,
				})
			}
		default:
			if len(m.Images) == 0 {
				req.Input = append(req.Input, responsesMessage{Role: m.Role, Content: m.Content})
				continue
			}
			var parts []responsesPart
			if m.Content != "" {
				parts = append(parts, responsesPart{Type: "input_text", Text: m.Content})
			}
			for _, img := range m.Images {
				parts = append(parts, responsesPart{Type: "input_image", ImageURL: img.dataURL()})
			}
			req.Input = append(req.Input, responsesMessage{Role: m.Role, Content: parts})
		}
	}
	return req
}

type responsesEvent struct {
	Type  string          `json:"type"`
	Delta json.RawMessage `json:"delta"`
	Item  json.RawMessage `json:"item"`

	// type "error"
	Code    any    `json:"code"`
	Message string `json:"message"`

	Response *struct {
		Error             *APIError `json:"error"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Usage *struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
			TotalTokens  int `json:"total_tokens"`
		} `json:"usage"`
	} `json:"response"`
}

// responsesParser converts Responses API events to chat-completions chunks.
type responsesParser struct {
	toolCalls int
}

func newResponsesParser() *responsesParser { return &responsesParser{} }

func (p *responsesParser) parse(data []byte) (*StreamResponse, bool, error) {
	var ev responsesEvent
	if err := json.Unmarshal(data, &ev); err != nil {
		return nil, true, &protocolError{fmt.Errorf("parse event %q: %w", truncateForLog(string(data), 200), err)}
	}

	switch ev.Type {
	case "response.output_text.delta", "response.refusal.delta":
		var text string
		if err := json.Unmarshal(ev.Delta, &text); err != nil {
			return nil, true, &protocolError{fmt.Errorf("parse text delta: %w", err)}
		}
		return deltaChunk(Message{Content: text}), false, nil

	case "response.output_item.done":
		var item struct {
			Type string `json:"type"`
			responsesFunctionCall
		}
		if err := json.Unmarshal(ev.Item, &item); err != nil {
			return nil, true, &protocolError{fmt.Errorf("parse output item: %w", err)}
		}
		chunk := &StreamResponse{}
		if item.Type == "function_call" {
			chunk = deltaChunk(Message{ToolCalls: []ToolCall{{
				Index:    p.toolCalls,
				ID:       item.CallID,
				Type:     "function",
				Function: FunctionCall{Name: item.Name, Arguments: item.Arguments},
			}}})
			p.toolCalls++
		}
		chunk.ResponseItems = []json.RawMessage{ev.Item}
		return chunk, false, nil

	case "response.completed", "response.incomplete":
		chunk := deltaChunk(Message{})
		chunk.Choices[0].FinishReason = "stop"
		if p.toolCalls > 0 {
			chunk.Choices[0].FinishReason = "tool_calls"
		}
		if r := ev.Response; r != nil {
			if ev.Type == "response.incomplete" && r.IncompleteDetails != nil {
				chunk.Choices[0].FinishReason = r.IncompleteDetails.Reason
				if r.IncompleteDetails.Reason == "max_output_tokens" {
					chunk.Choices[0].FinishReason = "length"
				}
			}
			if r.Usage != nil {
				chunk.Usage = &Usage{
					PromptTokens:     r.Usage.InputTokens,
					CompletionTokens: r.Usage.OutputTokens,
					TotalTokens:      r.Usage.TotalTokens,
				}
			}
		}
		return chunk, true, nil

	case "response.failed":
		se := &StatusError{Message: "the response failed"}
		if ev.Response != nil && ev.Response.Error != nil {
			se.Code, se.Message = codeString(ev.Response.Error.Code), ev.Response.Error.Message
		}
		return nil, true, se

	case "error":
		return nil, true, &StatusError{Code: codeString(ev.Code), Message: ev.Message}
	}
	return nil, false, nil
}

func deltaChunk(delta Message) *StreamResponse {
	return &StreamResponse{Choices: []Choice{{Delta: delta}}}
}

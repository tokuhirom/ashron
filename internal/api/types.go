package api

import (
	"encoding/base64"
	"encoding/json"
)

// ResponseFormat specifies the output format for the model response.
type ResponseFormat struct {
	Type string `json:"type"`
}

// ChatCompletionRequest represents a chat completion API request
type ChatCompletionRequest struct {
	Model            string    `json:"model"`
	Messages         []Message `json:"messages"`
	Temperature      float32   `json:"temperature,omitempty"`
	TopP             float32   `json:"top_p,omitempty"`
	MinP             float32   `json:"min_p,omitempty"`
	TopK             int       `json:"top_k,omitempty"`
	FrequencyPenalty float32   `json:"frequency_penalty,omitempty"`
	PresencePenalty  float32   `json:"presence_penalty,omitempty"`
	Stop             []string  `json:"stop,omitempty"`
	MaxTokens        int       `json:"max_tokens,omitempty"`
	// MaxCompletionTokens replaces MaxTokens on api.openai.com.
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	Stream              bool            `json:"stream,omitempty"`
	Tools               []Tool          `json:"tools,omitempty"`
	ToolChoice          interface{}     `json:"tool_choice,omitempty"`
	StreamOptions       *StreamOptions  `json:"stream_options,omitempty"`
	ResponseFormat      *ResponseFormat `json:"response_format,omitempty"`
	Seed                *int            `json:"seed,omitempty"`
	ParallelToolCalls   *bool           `json:"parallel_tool_calls,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	User                string          `json:"user,omitempty"`
}

// StreamOptions controls streaming behavior
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// Message represents a chat message
type Message struct {
	Role       string     `json:"role"`
	Content    string     `json:"content"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`

	// ReasoningContent is the separate chain-of-thought field emitted by some
	// OpenAI-compatible providers (DeepSeek, Kimi, ...). They require it to be
	// echoed back while a tool loop is in progress. See NormalizeMessages.
	ReasoningContent string `json:"reasoning_content,omitempty"`

	// ResponseItems holds the raw output items of an OpenAI Responses API turn
	// (including encrypted reasoning) so they can be replayed verbatim. It is
	// persisted with the session but never sent to chat-completions providers.
	ResponseItems []json.RawMessage `json:"response_items,omitempty"`

	// Images belong to a user message, or to the result of a tool that read one.
	Images []Image `json:"images,omitempty"`

	// parts makes MarshalJSON produce what the chat-completions API expects
	// instead of the form that is stored with a session.
	parts bool
}

// Image is an image that the model gets to see.
type Image struct {
	Name      string `json:"name,omitempty"`
	MediaType string `json:"media_type"`
	Data      []byte `json:"data"`
}

// dataURL returns the image as the APIs accept it.
func (i Image) dataURL() string {
	return "data:" + i.MediaType + ";base64," + base64.StdEncoding.EncodeToString(i.Data)
}

// contentPart is an element of the content of a chat-completions message.
type contentPart struct {
	Type     string        `json:"type"` // "text" or "image_url"
	Text     string        `json:"text,omitempty"`
	ImageURL *contentImage `json:"image_url,omitempty"`
}

type contentImage struct {
	URL string `json:"url"`
}

// Tool represents a function that can be called by the model
type Tool struct {
	Type     string      `json:"type"`
	Function FunctionDef `json:"function"`
}

// FunctionDef defines a function that can be called
type FunctionDef struct {
	Name        string `json:"name"`
	Description string `json:"description"`
	// Parameters is a JSON Schema object: FunctionParameters for built-in tools,
	// or the schema published by an MCP server.
	Parameters any `json:"parameters"`
}

type FunctionParameters struct {
	Type       string                      `json:"type"`
	Properties map[string]FunctionProperty `json:"properties"`
	Required   []string                    `json:"required"`
}

type FunctionProperty struct {
	Type        string   `json:"type"`
	Description string   `json:"description,omitempty"`
	Enum        []string `json:"enum,omitempty"`
	// Items describes the elements of an array.
	Items *FunctionProperty `json:"items,omitempty"`
	// Properties and Required describe an object.
	Properties map[string]FunctionProperty `json:"properties,omitempty"`
	Required   []string                    `json:"required,omitempty"`
}

// ToolCall represents a function call request from the model.
// Index is only populated in streaming deltas and is omitted when serializing
// messages back to the API.
type ToolCall struct {
	Index    int          `json:"index,omitempty"`
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function FunctionCall `json:"function"`
}

// FunctionCall contains the function name and arguments
type FunctionCall struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ChatCompletionResponse represents the API response
type ChatCompletionResponse struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

// Choice represents a response choice
type Choice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	Delta        Message `json:"delta,omitempty"`
	FinishReason string  `json:"finish_reason"`
}

// Usage tracks token usage
type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// StreamResponse represents a streaming response chunk
type StreamResponse struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   *Usage   `json:"usage,omitempty"`

	// Error is set by providers that report failures inside a 200 stream.
	Error *APIError `json:"error,omitempty"`

	// ResponseItems carries completed Responses API output items; it is filled
	// in by the Responses adapter, never by the wire format.
	ResponseItems []json.RawMessage `json:"-"`
}

// Error response from the API
type ErrorResponse struct {
	Error APIError `json:"error"`
}

type APIError struct {
	Message string      `json:"message"`
	Type    string      `json:"type"`
	Code    interface{} `json:"code"` // can be string or integer depending on the provider
}

// Tool execution results
type ToolResult struct {
	ToolCallID string `json:"tool_call_id"`
	Output     string `json:"output"`
	Error      error  `json:"error,omitempty"`
	// Images are shown to the model along with the output.
	Images []Image `json:"images,omitempty"`
}

// MarshalJSON customizes JSON serialization of Message.
// When an assistant message has tool_calls but no text content, many
// OpenAI-compatible APIs (e.g. GLM-4.7) require "content": null rather
// than "content": "". Sending an empty string causes a 400 "Extra data"
// error on those servers.
func (m Message) MarshalJSON() ([]byte, error) {
	// Use a separate type to avoid infinite recursion.
	type plain struct {
		Role       string     `json:"role"`
		Content    any        `json:"content"`
		ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
		ToolCallID string     `json:"tool_call_id,omitempty"`

		ReasoningContent string            `json:"reasoning_content,omitempty"`
		ResponseItems    []json.RawMessage `json:"response_items,omitempty"`
		Images           []Image           `json:"images,omitempty"`
	}
	p := plain{
		Role:             m.Role,
		ToolCalls:        m.ToolCalls,
		ToolCallID:       m.ToolCallID,
		ReasoningContent: m.ReasoningContent,
		ResponseItems:    m.ResponseItems,
	}
	switch {
	case m.parts && len(m.Images) > 0:
		var parts []contentPart
		if m.Content != "" {
			parts = append(parts, contentPart{Type: "text", Text: m.Content})
		}
		for _, img := range m.Images {
			parts = append(parts, contentPart{Type: "image_url", ImageURL: &contentImage{URL: img.dataURL()}})
		}
		p.Content = parts
	case m.Content != "" || len(m.ToolCalls) == 0:
		p.Content = m.Content
	}
	// else: Content stays nil → serialized as null
	if !m.parts {
		p.Images = m.Images
	}
	return json.Marshal(p)
}

// Helper function to create a user message
func NewUserMessage(content string) Message {
	return Message{
		Role:    "user",
		Content: content,
	}
}

// Helper function to create a system message
func NewSystemMessage(content string) Message {
	return Message{
		Role:    "system",
		Content: content,
	}
}

// Helper function to create a tool message
func NewToolMessage(toolCallID, content string) Message {
	return Message{
		Role:       "tool",
		Content:    content,
		ToolCallID: toolCallID,
	}
}

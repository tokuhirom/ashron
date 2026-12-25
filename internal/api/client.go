package api

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/tokuhirom/ashron/internal/config"
)

// Client talks to an OpenAI-compatible provider, either through the
// chat-completions API or (provider type "openai-responses") the Responses API.
type Client struct {
	providerCfg   *config.ProviderConfig
	modelCfg      *config.ModelConfig
	contextConfig *config.ContextConfig

	httpClient *http.Client
	baseURL    string
	timeout    time.Duration
	retryBase  time.Duration
}

// NewClient creates a new API client
func NewClient(providerCfg *config.ProviderConfig, modelCfg *config.ModelConfig, contextConfig *config.ContextConfig) *Client {
	timeout := providerCfg.Timeout
	if timeout == 0 {
		timeout = 5 * time.Minute
	}

	return &Client{
		providerCfg:   providerCfg,
		modelCfg:      modelCfg,
		contextConfig: contextConfig,
		// No http.Client.Timeout: it would also cut off long but healthy
		// streams. The timeout is applied to inactivity instead.
		httpClient: &http.Client{},
		baseURL:    strings.TrimSuffix(providerCfg.BaseURL, "/"),
		timeout:    timeout,
		retryBase:  time.Second,
	}
}

// StreamEvent represents a streaming response event
type StreamEvent struct {
	Data  *StreamResponse
	Error error
}

func (c *Client) usesResponsesAPI() bool {
	return c.providerCfg.Type == config.ProviderTypeOpenAIResponses
}

// StreamChatCompletionWithTools sends the conversation and streams the reply.
// Transient failures are retried until the provider starts responding. The
// provider timeout bounds the time without any data, not the whole response.
func (c *Client) StreamChatCompletionWithTools(ctx context.Context, messages []Message, tools []Tool) (<-chan StreamEvent, error) {
	path, payload := c.buildRequest(messages, tools)
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}
	slog.Info("Sending streaming request",
		slog.String("model", c.modelCfg.Model),
		slog.Int("messages", len(messages)),
		slog.Int("tools", len(tools)),
		slog.Int("bytes", len(body)))
	slog.Debug("API request payload", slog.String("path", path), slog.String("json", truncateForLog(string(body), 4000)))

	ctx, cancel := context.WithCancelCause(ctx)
	resp, idle, err := c.openStream(ctx, cancel, path, body)
	if err != nil {
		cancel(nil)
		return nil, err
	}

	events := make(chan StreamEvent)
	go func() {
		defer close(events)
		defer cancel(nil)
		defer idle.Stop()
		defer closeBody(resp.Body)

		send := func(ev StreamEvent) bool {
			select {
			case events <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}
		parse := parseChatChunk
		if c.usesResponsesAPI() {
			parse = newResponsesParser().parse
		}
		err := readSSE(resp.Body, func() { idle.Reset(c.timeout) }, func(data []byte) (bool, error) {
			chunk, done, err := parse(data)
			if err != nil {
				return true, err
			}
			if chunk != nil && !send(StreamEvent{Data: chunk}) {
				return true, nil
			}
			return done, nil
		})
		if cause := context.Cause(ctx); cause != nil && err != nil {
			err = cause
		}
		if err != nil {
			// ctx may already be cancelled by the idle timer, so don't use send.
			select {
			case events <- StreamEvent{Error: err}:
			case <-time.After(time.Second):
			}
		}
	}()
	return events, nil
}

// errIdleTimeout is not retried: with a slow provider that would only multiply
// an already long wait.
var errIdleTimeout error = &protocolError{errors.New("no data received from the provider within the configured timeout")}

// openStream performs the request with retries. The returned timer cancels ctx
// when it fires; callers must keep resetting it while data arrives.
func (c *Client) openStream(ctx context.Context, cancel context.CancelCauseFunc, path string, body []byte) (*http.Response, *time.Timer, error) {
	for attempt := 1; ; attempt++ {
		// Cancelling the parent on timeout would also prevent the retry, so
		// every attempt gets its own context, linked to the stream lifetime.
		attemptCtx, attemptCancel := context.WithCancelCause(ctx)
		timer := time.AfterFunc(c.timeout, func() { attemptCancel(errIdleTimeout) })

		resp, err := c.post(attemptCtx, path, body)
		if err == nil {
			timer.Stop()
			// From here on, inactivity ends the whole stream.
			return resp, time.AfterFunc(c.timeout, func() {
				cancel(errIdleTimeout)
				attemptCancel(errIdleTimeout)
			}), nil
		}
		timer.Stop()
		timedOut := errors.Is(context.Cause(attemptCtx), errIdleTimeout)
		attemptCancel(nil)

		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		if timedOut {
			err = errIdleTimeout
		}
		if timedOut || !IsRetryable(err) || attempt >= maxRequestAttempts {
			return nil, nil, err
		}
		delay := c.retryDelay(attempt, err)
		slog.Warn("API request failed, retrying",
			slog.Int("attempt", attempt), slog.Duration("delay", delay), slog.Any("error", err))
		if err := sleepContext(ctx, delay); err != nil {
			return nil, nil, err
		}
	}
}

func (c *Client) post(ctx context.Context, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(body))
	if err != nil {
		return nil, &protocolError{fmt.Errorf("create request: %w", err)}
	}
	req.Header.Set("Content-Type", "application/json")
	if c.providerCfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.providerCfg.APIKey)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		defer closeBody(resp.Body)
		return nil, statusError(resp)
	}
	return resp, nil
}

func (c *Client) buildRequest(messages []Message, tools []Tool) (path string, payload any) {
	if c.modelCfg.TextOnly {
		messages = withoutImages(messages)
	}
	messages = NormalizeMessages(messages)
	if c.usesResponsesAPI() {
		return "/responses", c.buildResponsesRequest(messages, tools)
	}

	for i := range messages {
		messages[i].ResponseItems = nil
		messages[i].parts = true
	}
	req := &ChatCompletionRequest{
		Model:            c.modelCfg.Model,
		Messages:         messages,
		Temperature:      c.modelCfg.Temperature,
		TopP:             c.modelCfg.TopP,
		MinP:             c.modelCfg.MinP,
		TopK:             c.modelCfg.TopK,
		FrequencyPenalty: c.modelCfg.FrequencyPenalty,
		PresencePenalty:  c.modelCfg.PresencePenalty,
		Stop:             c.modelCfg.Stop,
		Seed:             c.modelCfg.Seed,
		ReasoningEffort:  c.modelCfg.ReasoningEffort,
		Tools:            tools,
		Stream:           true,
		StreamOptions:    &StreamOptions{IncludeUsage: true},
	}
	if len(tools) > 0 {
		req.ParallelToolCalls = c.modelCfg.ParallelToolCalls
	}
	if c.modelCfg.ResponseFormat != "" {
		req.ResponseFormat = &ResponseFormat{Type: c.modelCfg.ResponseFormat}
	}
	if IsOpenAIHost(c.baseURL) {
		req.MaxCompletionTokens = c.modelCfg.MaxOutputTokens
	} else {
		req.MaxTokens = c.modelCfg.MaxOutputTokens
	}
	return "/chat/completions", req
}

// IsOpenAIHost reports whether baseURL points at OpenAI itself.
func IsOpenAIHost(baseURL string) bool {
	u, err := url.Parse(baseURL)
	return err == nil && u.Hostname() == "api.openai.com"
}

// readSSE calls handle for the data of every server-sent event until handle
// returns done, the stream ends, or an error occurs. Lines may be arbitrarily
// long and the space after "data:" is optional.
func readSSE(r io.Reader, onActivity func(), handle func(data []byte) (done bool, err error)) error {
	reader := bufio.NewReader(r)
	for {
		line, err := reader.ReadBytes('\n')
		onActivity()
		if data, ok := bytes.CutPrefix(bytes.TrimSpace(line), []byte("data:")); ok {
			data = bytes.TrimSpace(data)
			if bytes.Equal(data, []byte("[DONE]")) {
				return nil
			}
			if len(data) > 0 {
				done, herr := handle(data)
				if herr != nil || done {
					return herr
				}
			}
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func parseChatChunk(data []byte) (*StreamResponse, bool, error) {
	var chunk StreamResponse
	if err := json.Unmarshal(data, &chunk); err != nil {
		return nil, true, &protocolError{fmt.Errorf("parse chunk %q: %w", truncateForLog(string(data), 200), err)}
	}
	if chunk.Error != nil && chunk.Error.Message != "" {
		return nil, true, &StatusError{Type: chunk.Error.Type, Code: codeString(chunk.Error.Code), Message: chunk.Error.Message}
	}
	return &chunk, false, nil
}

const summarizeInstruction = `Create a concise but comprehensive summary of the conversation above.
You MUST preserve the following (in order of priority):
1. The user's current request, and their stated preferences, constraints, and instructions
2. Files modified or created, with exact paths and the nature of changes
3. Unresolved bugs, errors, or failing tests — include exact error messages
4. Architectural decisions and their rationale
5. Current state of the work and what still needs to be done
6. Key commands run and their outcomes (success/failure only for completed items)

You may aggressively compress or omit:
- Intermediate exploration steps that did not lead to changes
- Tool outputs that were only read for information gathering
- Redundant or superseded attempts

Write the summary as structured notes (not prose) to maximize information density.
Use file paths, function names, and concrete details rather than vague descriptions.
Do not call any tools. Reply with the summary only.`

// Summarize asks the model for a summary of the given conversation.
func (c *Client) Summarize(ctx context.Context, messages []Message) (string, error) {
	msgs := make([]Message, 0, len(messages)+1)
	msgs = append(append(msgs, messages...), NewUserMessage(summarizeInstruction))

	stream, err := c.StreamChatCompletionWithTools(ctx, msgs, nil)
	if err != nil {
		return "", fmt.Errorf("summarize: %w", err)
	}
	completion, err := Collect(stream, nil)
	if err != nil {
		return "", fmt.Errorf("summarize: %w", err)
	}
	if strings.TrimSpace(completion.Message.Content) == "" {
		return "", fmt.Errorf("summarize: empty response")
	}
	return completion.Message.Content, nil
}

// statusError turns a non-200 response into a StatusError.
func statusError(resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	slog.Error("API returned an error",
		slog.Int("status", resp.StatusCode), slog.String("body", truncateForLog(string(body), 4000)))

	se := &StatusError{StatusCode: resp.StatusCode, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"))}
	var errResp ErrorResponse
	if err := json.Unmarshal(body, &errResp); err == nil && errResp.Error.Message != "" {
		se.Message = errResp.Error.Message
		se.Type = errResp.Error.Type
		se.Code = codeString(errResp.Error.Code)
		return se
	}
	se.Message = truncateForLog(strings.TrimSpace(string(body)), 500)
	if se.Message == "" {
		se.Message = http.StatusText(resp.StatusCode)
	}
	return se
}

func codeString(code any) string {
	switch v := code.(type) {
	case nil:
		return ""
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	default:
		return fmt.Sprint(v)
	}
}

func closeBody(body io.Closer) {
	if err := body.Close(); err != nil {
		slog.Warn("Failed to close response body", slog.Any("error", err))
	}
}

func truncateForLog(s string, max int) string {
	if max <= 0 || len(s) <= max {
		return s
	}
	return s[:max] + "...(truncated " + strconv.Itoa(len(s)-max) + " bytes)"
}

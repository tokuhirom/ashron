package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tokuhirom/ashron/internal/config"
)

func testClient(t *testing.T, providerType string, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := NewClient(
		&config.ProviderConfig{Type: providerType, BaseURL: srv.URL, Timeout: 5 * time.Second},
		&config.ModelConfig{Model: "m", MaxOutputTokens: 123},
		&config.ContextConfig{MaxTokens: 65535})
	c.retryBase = time.Millisecond
	return c
}

func ask(t *testing.T, c *Client, msgs ...Message) (*Completion, error) {
	t.Helper()
	stream, err := c.StreamChatCompletionWithTools(t.Context(), msgs, nil)
	if err != nil {
		return nil, err
	}
	return Collect(stream, nil)
}

func sse(w io.Writer, lines ...string) {
	for _, l := range lines {
		_, _ = fmt.Fprintf(w, "data: %s\n\n", l)
	}
}

func TestStreamRetriesTransientErrors(t *testing.T) {
	var calls atomic.Int32
	c := testClient(t, "", func(w http.ResponseWriter, _ *http.Request) {
		switch calls.Add(1) {
		case 1:
			http.Error(w, `{"error":{"message":"slow down","type":"rate_limit"}}`, http.StatusTooManyRequests)
		case 2:
			http.Error(w, "bad gateway", http.StatusBadGateway)
		default:
			sse(w, `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, "[DONE]")
		}
	})
	got, err := ask(t, c, NewUserMessage("hi"))
	if err != nil || got.Message.Content != "ok" || calls.Load() != 3 {
		t.Fatalf("got %+v, err %v, calls %d", got, err, calls.Load())
	}
}

func TestStreamDoesNotRetryPermanentErrors(t *testing.T) {
	for _, tt := range []struct {
		status int
		body   string
	}{
		{http.StatusUnauthorized, `{"error":{"message":"bad key"}}`},
		{http.StatusTooManyRequests, `{"error":{"message":"no credit","code":"insufficient_quota"}}`},
	} {
		var calls atomic.Int32
		c := testClient(t, "", func(w http.ResponseWriter, _ *http.Request) {
			calls.Add(1)
			http.Error(w, tt.body, tt.status)
		})
		if _, err := ask(t, c, NewUserMessage("hi")); err == nil || calls.Load() != 1 {
			t.Errorf("status %d: err %v, calls %d", tt.status, err, calls.Load())
		}
	}
}

// The provider timeout limits inactivity, not the total length of a reply.
func TestStreamTimeoutIsPerChunk(t *testing.T) {
	c := testClient(t, "", func(w http.ResponseWriter, _ *http.Request) {
		for range 6 {
			sse(w, `{"choices":[{"delta":{"content":"x"}}]}`)
			w.(http.Flusher).Flush()
			time.Sleep(50 * time.Millisecond)
		}
		sse(w, `{"choices":[{"delta":{},"finish_reason":"stop"}]}`)
	})
	c.timeout = 200 * time.Millisecond
	if got, err := ask(t, c, NewUserMessage("hi")); err != nil || got.Message.Content != "xxxxxx" {
		t.Fatalf("got %+v, err %v", got, err)
	}

	stalled := testClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		sse(w, `{"choices":[{"delta":{"content":"x"}}]}`)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	})
	stalled.timeout = 100 * time.Millisecond
	if _, err := ask(t, stalled, NewUserMessage("hi")); !errors.Is(err, errIdleTimeout) {
		t.Fatalf("err = %v, want idle timeout", err)
	}
}

func TestStreamReportsErrorInsideStream(t *testing.T) {
	c := testClient(t, "", func(w http.ResponseWriter, _ *http.Request) {
		sse(w, `{"error":{"message":"overloaded","type":"server_error"}}`)
	})
	if _, err := ask(t, c, NewUserMessage("hi")); err == nil || !strings.Contains(err.Error(), "overloaded") || !IsRetryable(err) {
		t.Fatalf("err = %v", err)
	}
}

func TestChatRequestDoesNotSendContextWindowAsOutputLimit(t *testing.T) {
	var body map[string]any
	c := testClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		sse(w, `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
	})
	if _, err := ask(t, c, NewUserMessage("hi")); err != nil {
		t.Fatal(err)
	}
	if body["max_tokens"] != float64(123) {
		t.Fatalf("max_tokens = %v, want max_output_tokens (123)", body["max_tokens"])
	}
	c.modelCfg.MaxOutputTokens = 0
	body = nil
	if _, err := ask(t, c, NewUserMessage("hi")); err != nil {
		t.Fatal(err)
	}
	if v, ok := body["max_tokens"]; ok {
		t.Fatalf("max_tokens = %v, want it omitted", v)
	}
}

func collectChunks(chunks ...string) (*Completion, error) {
	ch := make(chan StreamEvent, len(chunks))
	for _, c := range chunks {
		var r StreamResponse
		if err := json.Unmarshal([]byte(c), &r); err != nil {
			panic(err)
		}
		ch <- StreamEvent{Data: &r}
	}
	close(ch)
	return Collect(ch, nil)
}

func TestCollectToolCalls(t *testing.T) {
	const finish = `{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`
	call := func(delta string) string {
		return `{"choices":[{"delta":{"tool_calls":[` + delta + `]}}]}`
	}
	tests := map[string]struct {
		chunks []string
		want   []string // name + arguments
	}{
		"first fragment in the opening delta": {
			[]string{call(`{"index":0,"id":"a","function":{"name":"f","arguments":"{\"x\""}}`), call(`{"index":0,"function":{"arguments":":1}"}}`)},
			[]string{`f{"x":1}`},
		},
		"complete arguments repeated": {
			[]string{call(`{"index":0,"id":"a","function":{"name":"f","arguments":"{\"x\":1}"}}`), call(`{"index":0,"function":{"arguments":"{\"x\":1}"}}`)},
			[]string{`f{"x":1}`},
		},
		"parallel calls without index": {
			[]string{call(`{"id":"a","function":{"name":"f","arguments":"{}"}}`), call(`{"id":"b","function":{"name":"g","arguments":"{}"}}`)},
			[]string{`f{}`, `g{}`},
		},
		"ID repeated on every delta": {
			[]string{call(`{"index":0,"id":"a","function":{"name":"f","arguments":"{\"x\""}}`), call(`{"index":0,"id":"a","function":{"arguments":":1}"}}`)},
			[]string{`f{"x":1}`},
		},
		"order is kept": {
			[]string{
				call(`{"index":0,"id":"a","function":{"name":"a"}}`), call(`{"index":1,"id":"b","function":{"name":"b"}}`),
				call(`{"index":2,"id":"c","function":{"name":"c"}}`), call(`{"index":3,"id":"d","function":{"name":"d"}}`),
			},
			[]string{"a{}", "b{}", "c{}", "d{}"},
		},
	}
	for name, tt := range tests {
		c, err := collectChunks(append(tt.chunks, finish)...)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		var got []string
		for _, tc := range c.Message.ToolCalls {
			got = append(got, tc.Function.Name+tc.Function.Arguments)
		}
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("%s: got %v, want %v", name, got, tt.want)
		}
	}
}

func TestCollectFinish(t *testing.T) {
	if _, err := collectChunks(`{"choices":[{"delta":{"content":"half"}}]}`); !errors.Is(err, ErrStreamInterrupted) {
		t.Fatalf("err = %v, want ErrStreamInterrupted", err)
	}
	c, err := collectChunks(
		`{"choices":[{"delta":{"content":"<think>hm</think>cut"},"finish_reason":"length"}]}`,
		`{"choices":[],"usage":{"total_tokens":7}}`)
	if err != nil || !c.Truncated() || c.Message.Content != "cut" || c.Usage == nil || c.Usage.TotalTokens != 7 {
		t.Fatalf("got %+v, err %v", c, err)
	}
}

func TestNormalizeMessages(t *testing.T) {
	call := func(id, args string) ToolCall {
		return ToolCall{ID: id, Function: FunctionCall{Name: "f", Arguments: args}}
	}
	got := NormalizeMessages([]Message{
		NewSystemMessage("one"),
		NewSystemMessage("two"),
		NewUserMessage("q1"),
		{Role: "assistant", ToolCalls: []ToolCall{call("a", `{}`), call("b", `{"broken`)}, ReasoningContent: "old"},
		NewToolMessage("a", "ra"),
		NewSystemMessage("mode"),
		NewToolMessage("zzz", "orphan"),
		{Role: "assistant"},
		NewUserMessage("q2"),
		{Role: "assistant", ToolCalls: []ToolCall{call("c", `{}`)}, ReasoningContent: "current"},
	})

	var shape []string
	for _, m := range got {
		s := m.Role + ":" + m.ToolCallID + m.Content
		if strings.Contains(m.Content, "interrupted") {
			s = m.Role + ":" + m.ToolCallID + "!"
		}
		shape = append(shape, s)
	}
	want := []string{
		"system:one\n\ntwo", "user:q1", "assistant:", "tool:ara", "tool:b!",
		"user:<system-reminder>\nmode\n</system-reminder>", "user:q2", "assistant:", "tool:c!",
	}
	if !reflect.DeepEqual(shape, want) {
		t.Fatalf("got  %q\nwant %q", shape, want)
	}
	if args := got[2].ToolCalls[1].Function.Arguments; args != "{}" {
		t.Errorf("invalid arguments must be replaced, got %q", args)
	}
	if got[2].ReasoningContent != "" || got[7].ReasoningContent != "current" {
		t.Errorf("reasoning must be kept for the current tool loop only")
	}
}

func TestResponsesAPI(t *testing.T) {
	var body struct {
		Instructions string            `json:"instructions"`
		Store        *bool             `json:"store"`
		Input        []json.RawMessage `json:"input"`
	}
	c := testClient(t, config.ProviderTypeOpenAIResponses, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			t.Errorf("path = %s", r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		sse(w,
			`{"type":"response.created","response":{}}`,
			`{"type":"response.output_item.done","item":{"type":"reasoning","id":"rs_1","encrypted_content":"SECRET"}}`,
			`{"type":"response.output_text.delta","delta":"Let me look."}`,
			`{"type":"response.output_item.done","item":{"type":"message","id":"msg_1","role":"assistant","content":[{"type":"output_text","text":"Let me look."}]}}`,
			`{"type":"response.output_item.done","item":{"type":"function_call","id":"fc_1","call_id":"call_1","name":"read_file","arguments":"{\"path\":\"a\"}"}}`,
			`{"type":"response.completed","response":{"usage":{"input_tokens":5,"output_tokens":3,"total_tokens":8}}}`)
	})

	first, err := ask(t, c, NewSystemMessage("sys"), NewUserMessage("read a"))
	if err != nil {
		t.Fatal(err)
	}
	if body.Instructions != "sys" || body.Store == nil || *body.Store {
		t.Fatalf("unexpected request: %+v", body)
	}
	if first.Message.Content != "Let me look." || len(first.Message.ToolCalls) != 1 ||
		first.Message.ToolCalls[0].ID != "call_1" || first.Usage.TotalTokens != 8 || first.FinishReason != "tool_calls" {
		t.Fatalf("unexpected completion: %+v", first)
	}

	// The items, including the reasoning, survive a session file and are replayed.
	saved, err := json.Marshal(first.Message)
	if err != nil {
		t.Fatal(err)
	}
	var restored Message
	if err := json.Unmarshal(saved, &restored); err != nil {
		t.Fatal(err)
	}
	if _, err := ask(t, c, NewUserMessage("read a"), restored, NewToolMessage("call_1", "content")); err != nil {
		t.Fatal(err)
	}
	if len(body.Input) != 5 || !strings.Contains(string(body.Input[1]), "SECRET") ||
		!strings.Contains(string(body.Input[4]), "function_call_output") {
		t.Fatalf("unexpected replay: %s", body.Input)
	}
}

func TestChatAPIDoesNotReceiveResponseItems(t *testing.T) {
	c := testClient(t, "", func(w http.ResponseWriter, r *http.Request) {
		if raw, _ := io.ReadAll(r.Body); strings.Contains(string(raw), "response_items") {
			t.Errorf("request contains response_items: %s", raw)
		}
		sse(w, `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
	})
	_, err := ask(t, c, NewUserMessage("q"), Message{Role: "assistant", Content: "a", ResponseItems: []json.RawMessage{[]byte(`{}`)}}, NewUserMessage("q"))
	if err != nil {
		t.Fatal(err)
	}
}

func TestStreamCancel(t *testing.T) {
	c := testClient(t, "", func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(50*time.Millisecond, cancel)
	if _, err := c.StreamChatCompletionWithTools(ctx, []Message{NewUserMessage("hi")}, nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

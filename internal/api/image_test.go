package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/config"
)

func TestImagesInRequests(t *testing.T) {
	img := Image{Name: "a.png", MediaType: "image/png", Data: []byte("abc")}
	user := NewUserMessage("look")
	user.Images = []Image{img}
	result1, result2 := NewToolMessage("1", "one"), NewToolMessage("2", "two")
	result1.Images = []Image{img}
	conversation := []Message{
		user,
		{Role: "assistant", ToolCalls: []ToolCall{{ID: "1", Function: FunctionCall{Name: "f", Arguments: "{}"}}, {ID: "2", Function: FunctionCall{Name: "f", Arguments: "{}"}}}},
		result1, result2,
	}
	const url = "data:image/png;base64,YWJj"

	for provider, want := range map[string][]string{
		config.ProviderTypeOpenAICompat: {
			`"content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"` + url + `"}}]`,
			`"content":"two","tool_call_id":"2"},{"role":"user","content":[`,
		},
		config.ProviderTypeOpenAIResponses: {
			`"content":[{"type":"input_text","text":"look"},{"type":"input_image","image_url":"` + url + `"}]`,
			`"output":"two"},{"role":"user","content":[`,
		},
	} {
		var body string
		c := testClient(t, provider, func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			body = string(b)
			w.WriteHeader(http.StatusBadRequest)
		})
		_, _ = ask(t, c, conversation...)
		for _, w := range want {
			if !strings.Contains(body, w) {
				t.Errorf("%s: missing %s in\n%s", provider, w, body)
			}
		}
		if strings.Contains(body, `"images"`) {
			t.Errorf("%s: the stored form was sent", provider)
		}

		c.modelCfg.TextOnly = true
		_, _ = ask(t, c, conversation...)
		if strings.Contains(body, url) || !strings.Contains(body, "does not support images") {
			t.Errorf("%s: text-only request:\n%s", provider, body)
		}
	}
	if raw, err := json.Marshal(user); err != nil || !strings.Contains(string(raw), `"content":"look","images":[`) {
		t.Errorf("stored form: %s, %v", raw, err)
	}
}

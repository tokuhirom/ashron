package tools

import (
	"encoding/json"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
)

func TestResolvePaths(t *testing.T) {
	for _, c := range []struct{ name, args, key, want string }{
		{"read_file", `{"path":"a/b.go","limit":3}`, "path", "/w/a/b.go"},
		{"read_file", `{"Path":"a.go"}`, "path", "/w/a.go"},
		{"read_file", `{"path":"/etc/hosts"}`, "path", "/etc/hosts"},
		{"write_file", `{"path":"../x","content":"y"}`, "path", "/x"},
		{"grep_files", `{"pattern":"x"}`, "path", "/w"},
		{"execute_command", `{"command":"ls"}`, "working_dir", "/w"},
		{"execute_command", `{"command":"ls","working_dir":"sub"}`, "working_dir", "/w/sub"},
	} {
		tc := ResolvePaths(api.ToolCall{Function: api.FunctionCall{Name: c.name, Arguments: c.args}}, "/w")
		var got map[string]any
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &got); err != nil {
			t.Fatal(err)
		}
		if got[c.key] != c.want {
			t.Errorf("%s %s: got %v, want %s", c.name, c.args, got, c.want)
		}
	}
	for _, args := range []string{`{"path":""}`, `{broken`, `null`} {
		tc := api.ToolCall{Function: api.FunctionCall{Name: "read_file", Arguments: args}}
		if got := ResolvePaths(tc, "/w").Function.Arguments; got != args {
			t.Errorf("%s became %s", args, got)
		}
	}
}

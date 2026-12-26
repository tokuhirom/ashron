package tools

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
)

type workspaceKey struct{}

// WithWorkspace makes commands and formatters use dir instead of the working
// directory of the process, also as the directory that the sandbox lets them
// write to.
func WithWorkspace(ctx context.Context, dir string) context.Context {
	return context.WithValue(ctx, workspaceKey{}, dir)
}

func workspaceDir(ctx context.Context) (string, error) {
	if dir, ok := ctx.Value(workspaceKey{}).(string); ok {
		return dir, nil
	}
	return os.Getwd()
}

// ResolvePaths returns the call with its paths resolved against dir, so that
// approval, preview and execution agree on the files it means.
func ResolvePaths(tc api.ToolCall, dir string) api.ToolCall {
	key, optional := "path", false
	switch tc.Function.Name {
	case "read_file", "get_diagnostics", "write_file", "search_and_replace", "multi_edit", "replace_range":
	case "list_directory", "find_files", "grep_files":
		optional = true
	case "execute_command":
		key, optional = "working_dir", true
	default:
		return tc
	}
	var args map[string]json.RawMessage
	if json.Unmarshal([]byte(tc.Function.Arguments), &args) != nil || args == nil {
		return tc
	}
	var path string
	for k, raw := range args {
		if strings.EqualFold(k, key) { // the tools ignore the case, too
			if json.Unmarshal(raw, &path) != nil {
				return tc
			}
			delete(args, k)
		}
	}
	if strings.TrimSpace(path) == "" {
		if !optional {
			return tc
		}
		path = dir
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	raw, err := json.Marshal(path)
	if err != nil {
		return tc
	}
	args[key] = raw
	resolved, err := json.Marshal(args)
	if err != nil {
		return tc
	}
	tc.Function.Arguments = string(resolved)
	return tc
}

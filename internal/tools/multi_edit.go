package tools

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

type MultiEditArgs struct {
	Path  string     `json:"path"`
	Edits []TextEdit `json:"edits"`
}

// TextEdit is one replacement of a MultiEdit call.
type TextEdit struct {
	Search     string `json:"search"`
	Replace    string `json:"replace"`
	ReplaceAll bool   `json:"replace_all"`
}

// MultiEdit applies several replacements to one file. Either all of them are
// written or none.
func MultiEdit(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	var args MultiEditArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return errorResult(toolCallID, fmt.Errorf("invalid arguments: %w", err))
	}
	if strings.TrimSpace(args.Path) == "" {
		return errorResult(toolCallID, errors.New("path is required"))
	}
	path := filepath.Clean(args.Path)
	content, err := os.ReadFile(path)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	edited, replaced, err := applyEdits(string(content), args.Edits)
	if err != nil {
		return errorResult(toolCallID, fmt.Errorf("%w. Nothing was changed", err))
	}
	return writeEdited(toolCallID, path, edited, replaced)
}

// applyEdits applies the edits in order, each to the result of the previous one.
func applyEdits(content string, edits []TextEdit) (string, int, error) {
	if len(edits) == 0 {
		return "", 0, errors.New("edits must not be empty")
	}
	total := 0
	for i, e := range edits {
		if e.Search == "" {
			return "", 0, fmt.Errorf("edit %d: search must not be empty", i+1)
		}
		next, n, err := replaceText(content, SearchAndReplaceArgs{Search: e.Search, Replace: e.Replace, ReplaceAll: e.ReplaceAll})
		if err != nil {
			return "", 0, fmt.Errorf("edit %d: %w", i+1, err)
		}
		content, total = next, total+n
	}
	return content, total, nil
}

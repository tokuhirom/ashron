package tools

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

type SearchAndReplaceArgs struct {
	Path    string `json:"path"`
	Search  string `json:"search"`
	Replace string `json:"replace"`
	// ReplaceAll must be set to change more than one occurrence.
	ReplaceAll bool `json:"replace_all"`
}

func SearchAndReplace(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	result := api.ToolResult{ToolCallID: toolCallID}

	var args SearchAndReplaceArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		slog.Error("Failed to parse tool arguments", slog.Any("error", err), slog.String("tool", "search_and_replace"))
		result.Error = fmt.Errorf("invalid arguments: %w", err)
		result.Output = fmt.Sprintf("Error: Failed to parse arguments - %v", err)
		return result
	}
	if strings.TrimSpace(args.Path) == "" {
		result.Error = fmt.Errorf("path is required")
		result.Output = "Error: path is required"
		return result
	}
	if args.Search == "" {
		result.Error = fmt.Errorf("search must not be empty")
		result.Output = "Error: search must not be empty"
		return result
	}

	path := filepath.Clean(args.Path)
	oldContent, err := os.ReadFile(path)
	if err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error reading file: %v", err)
		return result
	}

	newContent, occurrences, err := replaceText(string(oldContent), args)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	return writeEdited(toolCallID, path, newContent, occurrences)
}

// writeEdited replaces the contents of an existing file, after a backup.
func writeEdited(toolCallID, path, newContent string, occurrences int) api.ToolResult {
	result := api.ToolResult{ToolCallID: toolCallID}
	change, err := AnalyzeWriteFileChange(path, newContent)
	if err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error analyzing file changes: %v", err)
		return result
	}

	backupPath, err := createBackup(path)
	if err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error creating backup: %v", err)
		return result
	}

	if err := atomicWrite(path, []byte(newContent)); err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error writing file: %v", err)
		return result
	}

	result.Output = fmt.Sprintf(
		"Successfully replaced %d occurrence(s) in %s\nChange summary: lines %d -> %d, +%d -%d\nBackup: %s",
		occurrences, path, change.OldLines, change.NewLines, change.Added, change.Removed, backupPath,
	)
	if change.Unchanged {
		result.Output += "\nNote: content is unchanged"
	}
	return result
}

// replaceText applies the edit to content and returns the number of
// replacements. Ambiguous edits are rejected rather than guessed.
func replaceText(content string, args SearchAndReplaceArgs) (string, int, error) {
	search, replace := args.Search, args.Replace
	occurrences := strings.Count(content, search)
	if occurrences == 0 && strings.Contains(content, "\r\n") && !strings.Contains(search, "\r\n") {
		// read_file shows CRLF files without the \r, so accept that and keep
		// the file's line endings.
		search = strings.ReplaceAll(search, "\n", "\r\n")
		replace = strings.ReplaceAll(strings.ReplaceAll(replace, "\r\n", "\n"), "\n", "\r\n")
		occurrences = strings.Count(content, search)
	}
	switch {
	case occurrences == 0:
		return "", 0, fmt.Errorf("search text not found%s", nearMatchHint(content, args.Search))
	case occurrences > 1 && !args.ReplaceAll:
		return "", 0, fmt.Errorf("search text matches %d places; include more surrounding lines to make it unique, or set replace_all", occurrences)
	}
	return strings.ReplaceAll(content, search, replace), occurrences, nil
}

// nearMatchHint points at a place that matches when whitespace is ignored,
// which is the most common reason for a failed edit.
func nearMatchHint(content, search string) string {
	want := splitLines(strings.TrimSpace(search))
	lines := splitLines(content)
	if len(want) == 0 {
		return ""
	}
	for i := 0; i+len(want) <= len(lines); i++ {
		matched := true
		for j := range want {
			if strings.TrimSpace(lines[i+j]) != strings.TrimSpace(want[j]) {
				matched = false
				break
			}
		}
		if matched {
			return fmt.Sprintf("; lines %d-%d differ only in whitespace, read them again and copy them exactly", i+1, i+len(want))
		}
	}
	return "; read the file again, it may have changed"
}

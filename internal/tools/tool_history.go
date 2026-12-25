package tools

import (
	"fmt"
	"strings"
)

const (
	defaultToolHistoryLimit = 20000
	// read_file pages its own output, so this only guards against surprises.
	readFileHistoryLimit = 60000
	commandHistoryLimit  = 30000
	searchHistoryLimit   = 20000
)

// FitToolResult is CompactToolResultForHistory for small context windows: one
// result never takes more than about a quarter of a window of maxTokens.
func FitToolResult(toolName, output string, maxTokens int) string {
	output = CompactToolResultForHistory(toolName, output)
	if maxTokens <= 0 || len(output) <= maxTokens {
		return output // a quarter of the window at ~4 bytes per token
	}
	return compactCommandResult(output, maxTokens)
}

// CompactToolResultForHistory limits the amount of tool output saved into
// conversation history to reduce token usage in follow-up requests.
// Different tools use different compaction strategies optimized for their output.
func CompactToolResultForHistory(toolName, output string) string {
	switch toolName {
	case "find_files", "grep_files":
		return compactSearchResult(output, searchHistoryLimit)
	case "list_directory":
		return compactForHistory(output, defaultToolHistoryLimit)
	case "execute_command", "command_output":
		return compactCommandResult(output, commandHistoryLimit)
	case "read_file":
		return compactForHistory(output, readFileHistoryLimit)
	case "fetch_url":
		return compactForHistory(output, commandHistoryLimit)
	default:
		return compactForHistory(output, defaultToolHistoryLimit)
	}
}

// compactSearchResult preserves match count and top results for search tools.
func compactSearchResult(output string, limit int) string {
	if len(output) <= limit {
		return output
	}
	lines := strings.Split(output, "\n")
	lineCount := len(lines)

	// Keep as many lines as fit within the limit.
	var kept []string
	total := 0
	for _, line := range lines {
		if total+len(line)+1 > limit-100 { // reserve space for summary
			break
		}
		kept = append(kept, line)
		total += len(line) + 1
	}
	summary := fmt.Sprintf("\n[truncated: showing %d of %d lines, %d bytes total]",
		len(kept), lineCount, len(output))
	return strings.Join(kept, "\n") + summary
}

// compactCommandResult uses a 50/50 head/tail split to preserve error messages
// that typically appear at the end of command output.
func compactCommandResult(output string, limit int) string {
	if len(output) <= limit {
		return output
	}
	// For command output, keep more from the tail (error messages tend to be at the end).
	headLen := limit / 2
	tailLen := limit - headLen
	head := strings.ToValidUTF8(output[:headLen], "")
	tail := strings.ToValidUTF8(output[len(output)-tailLen:], "")
	return fmt.Sprintf(
		"%s\n\n[truncated: kept first %d and last %d of %d bytes]\n\n%s",
		head, headLen, tailLen, len(output), tail,
	)
}

func compactForHistory(s string, limit int) string {
	if len(s) <= limit || limit <= 0 {
		return s
	}
	headLen := (limit * 3) / 4
	if headLen <= 0 {
		headLen = limit
	}
	tailLen := limit - headLen
	if tailLen < 0 {
		tailLen = 0
	}
	head := strings.ToValidUTF8(s[:headLen], "")
	if tailLen == 0 {
		return fmt.Sprintf("%s\n\n[truncated for history: kept first %d of %d bytes]", head, headLen, len(s))
	}
	tail := strings.ToValidUTF8(s[len(s)-tailLen:], "")
	return fmt.Sprintf(
		"%s\n\n[truncated for history: kept first %d and last %d of %d bytes]\n\n%s",
		head,
		headLen,
		tailLen,
		len(s),
		tail,
	)
}

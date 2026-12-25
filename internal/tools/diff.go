package tools

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
)

const diffContextLines = 3

// PreviewEdit returns the diff an edit tool call would produce, without
// applying it. It returns "" for other tools and for edits that will fail.
func PreviewEdit(tc api.ToolCall) string {
	var target struct {
		Path string `json:"path"`
	}
	raw := []byte(tc.Function.Arguments)
	if json.Unmarshal(raw, &target) != nil || target.Path == "" {
		return ""
	}
	oldContent, _, err := readExistingFile(filepath.Clean(target.Path))
	if err != nil {
		return ""
	}

	var newContent string
	switch tc.Function.Name {
	case "write_file":
		var args WriteFileArgs
		if json.Unmarshal(raw, &args) != nil {
			return ""
		}
		newContent = args.Content
	case "search_and_replace":
		var args SearchAndReplaceArgs
		if json.Unmarshal(raw, &args) != nil || args.Search == "" {
			return ""
		}
		if newContent, _, err = replaceText(oldContent, args); err != nil {
			return ""
		}
	case "multi_edit":
		var args MultiEditArgs
		if json.Unmarshal(raw, &args) != nil {
			return ""
		}
		if newContent, _, err = applyEdits(oldContent, args.Edits); err != nil {
			return ""
		}
	case "replace_range":
		var args ReplaceRangeArgs
		if json.Unmarshal(raw, &args) != nil {
			return ""
		}
		if newContent, err = replaceLines(oldContent, args); err != nil {
			return ""
		}
	default:
		return ""
	}
	return lineDiff(splitLines(oldContent), splitLines(newContent))
}

// lineDiff renders one hunk per changed region as "+/-/space" prefixed lines
// with line numbers.
func lineDiff(oldLines, newLines []string) string {
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(oldLines)-prefix && suffix < len(newLines)-prefix &&
		oldLines[len(oldLines)-1-suffix] == newLines[len(newLines)-1-suffix] {
		suffix++
	}
	a := oldLines[prefix : len(oldLines)-suffix]
	b := newLines[prefix : len(newLines)-suffix]
	if len(a) == 0 && len(b) == 0 {
		return ""
	}

	type op struct {
		kind byte
		line int // 1-based number in the new file, or the old one for removals
		text string
	}
	var ops []op
	for i := max(0, prefix-diffContextLines); i < prefix; i++ {
		ops = append(ops, op{' ', i + 1, oldLines[i]})
	}

	n, m := len(a), len(b)
	if n*m <= 2_000_000 {
		lcs := make([][]int32, n+1)
		for i := range lcs {
			lcs[i] = make([]int32, m+1)
		}
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if a[i] == b[j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < n || j < m {
			switch {
			case i < n && j < m && a[i] == b[j]:
				ops = append(ops, op{' ', prefix + j + 1, b[j]})
				i++
				j++
			case i < n && (j == m || lcs[i+1][j] >= lcs[i][j+1]):
				ops = append(ops, op{'-', prefix + i + 1, a[i]})
				i++
			default:
				ops = append(ops, op{'+', prefix + j + 1, b[j]})
				j++
			}
		}
	} else { // too large to align: show the region as replaced
		for i, l := range a {
			ops = append(ops, op{'-', prefix + i + 1, l})
		}
		for j, l := range b {
			ops = append(ops, op{'+', prefix + j + 1, l})
		}
	}
	for i := len(newLines) - suffix; i < min(len(newLines)-suffix+diffContextLines, len(newLines)); i++ {
		ops = append(ops, op{' ', i + 1, newLines[i]})
	}

	// Collapse long unchanged runs.
	near := make([]bool, len(ops))
	for i, o := range ops {
		if o.kind == ' ' {
			continue
		}
		for k := max(0, i-diffContextLines); k <= min(len(ops)-1, i+diffContextLines); k++ {
			near[k] = true
		}
	}
	var sb strings.Builder
	for i, o := range ops {
		if near[i] {
			fmt.Fprintf(&sb, "%c%5d  %s\n", o.kind, o.line, clipLine(o.text, maxGrepLineLength))
		} else if i == 0 || near[i-1] {
			sb.WriteString("  ...\n")
		}
	}
	return strings.TrimRight(sb.String(), "\n")
}

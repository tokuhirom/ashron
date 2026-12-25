package tools

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/media"
)

const (
	defaultReadLines  = 2000
	maxReadLineLength = 2000
)

type ReadFileArgs struct {
	Path   string `json:"path"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

// ReadFile returns the numbered lines of a text file, or an image.
func ReadFile(cfg *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	var args ReadFileArgs
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return errorResult(toolCallID, fmt.Errorf("invalid arguments: %w", err))
	}
	if strings.TrimSpace(args.Path) == "" {
		return errorResult(toolCallID, errors.New("path is required"))
	}
	path := filepath.Clean(args.Path)
	st, err := os.Stat(path)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	if st.IsDir() {
		return errorResult(toolCallID, fmt.Errorf("%s is a directory; use list_directory", path))
	}
	if !st.Mode().IsRegular() {
		return errorResult(toolCallID, fmt.Errorf("%s is not a regular file", path))
	}
	file, err := os.Open(path)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	defer func() { _ = file.Close() }()

	reader := bufio.NewReaderSize(file, 64*1024)
	head, _ := reader.Peek(8000)
	if media.IsImage(head) {
		img, err := media.Load(path)
		if err != nil {
			return errorResult(toolCallID, err)
		}
		return api.ToolResult{ToolCallID: toolCallID, Output: fmt.Sprintf("[image %s, shown below]", path), Images: []api.Image{img}}
	}
	if isBinary(head) {
		return errorResult(toolCallID, fmt.Errorf("%s is a binary file (%d bytes)", path, st.Size()))
	}

	start := max(args.Offset, 1)
	limit := args.Limit
	if limit <= 0 {
		limit = defaultReadLines
	}

	var out strings.Builder
	lineNo := 0
	for {
		line, err := reader.ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return errorResult(toolCallID, err)
		}
		if line != "" {
			lineNo++
			if lineNo >= start {
				if lineNo >= start+limit || out.Len() > cfg.MaxOutputSize {
					fmt.Fprintf(&out, "[more lines follow; continue with offset=%d]\n", lineNo)
					break
				}
				fmt.Fprintf(&out, "%6d\t%s\n", lineNo, clipLine(strings.TrimRight(line, "\r\n"), maxReadLineLength))
			}
		}
		if err != nil {
			break
		}
	}
	if out.Len() == 0 {
		if lineNo == 0 {
			return api.ToolResult{ToolCallID: toolCallID, Output: "[empty file]"}
		}
		return errorResult(toolCallID, fmt.Errorf("offset %d is past the end of the file (%d lines)", start, lineNo))
	}
	return api.ToolResult{ToolCallID: toolCallID, Output: out.String()}
}

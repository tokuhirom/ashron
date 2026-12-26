package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/tokuhirom/ashron/internal/config"
)

const formatTimeout = 30 * time.Second

// formatEdited runs the configured formatter on the file that an edit tool has
// changed. It returns a note for the model, or "" if there is nothing to say.
func formatEdited(ctx context.Context, cfg *config.ToolsConfig, argsJSON string) string {
	var args struct {
		Path string `json:"path"`
	}
	if len(cfg.Formatters) == 0 || json.Unmarshal([]byte(argsJSON), &args) != nil {
		return ""
	}
	path, err := filepath.Abs(args.Path)
	if err != nil {
		return ""
	}
	workspace, err := workspaceDir(ctx)
	if err != nil {
		return ""
	}
	f, ok := findFormatter(cfg.Formatters, workspace, path)
	if !ok {
		return ""
	}
	before, err := os.ReadFile(path)
	if err != nil {
		return ""
	}

	words := make([]string, len(f.Command))
	for i, word := range f.Command {
		words[i] = shellQuote(strings.ReplaceAll(word, "$FILE", path))
	}
	ctx, cancel := context.WithTimeout(ctx, formatTimeout)
	defer cancel()
	// Formatters can be code from the project, so they run in the sandbox.
	cmd, _, err := buildShellCommand(ctx, cfg, ExecuteCommandArgs{}, strings.Join(words, " "), "")
	if err != nil {
		return fmt.Sprintf("Note: %s could not run: %v", f.Name, err)
	}
	killProcessGroupOnCancel(cmd)
	cmd.WaitDelay = 2 * time.Second
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Sprintf("Note: the formatter %s failed (%v):\n%s", f.Name, err, compactCommandResult(strings.TrimSpace(string(out)), 2000))
	}
	after, err := os.ReadFile(path)
	if err != nil || bytes.Equal(before, after) {
		return ""
	}
	return fmt.Sprintf("Note: %s reformatted the file afterwards, so it differs from what you wrote. Read the affected part again before you edit it.", f.Name)
}

// findFormatter returns the first formatter that can handle the file. Files
// outside the workspace are not writable in the sandbox.
func findFormatter(formatters []config.Formatter, workspace, path string) (config.Formatter, bool) {
	if real, err := filepath.EvalSymlinks(workspace); err == nil {
		workspace = real
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return config.Formatter{}, false
	}
	if rel, err := filepath.Rel(workspace, real); err != nil || !filepath.IsLocal(rel) {
		return config.Formatter{}, false
	}
	for _, f := range formatters {
		if !slices.Contains(f.Extensions, filepath.Ext(path)) {
			continue
		}
		if _, err := exec.LookPath(f.Command[0]); err != nil {
			continue
		}
		exists := func(name string) bool { _, err := os.Stat(filepath.Join(workspace, name)); return err == nil }
		if len(f.Requires) == 0 || slices.ContainsFunc(f.Requires, exists) {
			return f, true
		}
	}
	return config.Formatter{}, false
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

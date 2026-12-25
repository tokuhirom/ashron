// Package agentsmd reads the instructions that users and projects give to agents.
package agentsmd

import (
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tokuhirom/ashron/internal/project"
)

// ReadAgentsMD returns the user's own instructions followed by those of the
// project, from the general to the specific.
func ReadAgentsMD() string {
	var parts []string
	if global := read(filepath.Join(project.ConfigDir(), "AGENTS.md")); global != "" {
		parts = append(parts, global)
	}
	if project := ReadProject(); project != "" {
		parts = append(parts, project)
	}
	return strings.Join(parts, "\n\n")
}

// ReadProject returns the instructions of the project: every AGENTS.md from the
// root of the repository down to the working directory. Where there is none,
// CLAUDE.md is used.
func ReadProject() string {
	dirs := project.Dirs()
	var parts []string
	for _, dir := range slices.Backward(dirs) {
		if text := readDir(dir); text != "" {
			parts = append(parts, text)
		}
	}
	if len(parts) > 0 || len(dirs) == 0 {
		return strings.Join(parts, "\n\n")
	}
	// A directory that holds several repositories can have a common file.
	for dir := filepath.Dir(dirs[len(dirs)-1]); ; dir = filepath.Dir(dir) {
		if text := read(filepath.Join(dir, "AGENTS.md")); text != "" || dir == filepath.Dir(dir) {
			return text
		}
	}
}

func readDir(dir string) string {
	if text := read(filepath.Join(dir, "AGENTS.md")); text != "" {
		return text
	}
	return read(filepath.Join(dir, "CLAUDE.md"))
}

func read(path string) string {
	content, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Error("Failed to read instructions", slog.String("path", path), slog.Any("error", err))
		}
		return ""
	}
	slog.Info("Found instructions", slog.String("path", path))
	return strings.TrimSpace(string(content))
}

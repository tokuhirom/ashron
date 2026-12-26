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

// File is a file with instructions.
type File struct {
	Path string
	Text string
}

// ReadAll returns the user's own instructions followed by those of the project,
// from the general to the specific.
func ReadAll() []File {
	var files []File
	if f, ok := read(filepath.Join(project.ConfigDir(), "AGENTS.md")); ok {
		files = append(files, f)
	}
	return append(files, ReadProject()...)
}

// ReadProject returns the instructions of the project: every AGENTS.md from the
// root of the repository down to the working directory. Where there is none,
// CLAUDE.md is used.
func ReadProject() []File {
	dirs := project.Dirs()
	var files []File
	for _, dir := range slices.Backward(dirs) {
		if f, ok := ReadDir(dir); ok {
			files = append(files, f)
		}
	}
	if len(files) > 0 || len(dirs) == 0 {
		return files
	}
	// A directory that holds several repositories can have a common file.
	for dir := filepath.Dir(dirs[len(dirs)-1]); ; dir = filepath.Dir(dir) {
		if f, ok := read(filepath.Join(dir, "AGENTS.md")); ok {
			return []File{f}
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

// ReadDir returns the instructions in a single directory, if it has any.
func ReadDir(dir string) (File, bool) {
	if f, ok := read(filepath.Join(dir, "AGENTS.md")); ok {
		return f, true
	}
	return read(filepath.Join(dir, "CLAUDE.md"))
}

func read(path string) (File, bool) {
	content, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Error("Failed to read instructions", slog.String("path", path), slog.Any("error", err))
		}
		return File{}, false
	}
	text := strings.TrimSpace(string(content))
	return File{Path: path, Text: text}, text != ""
}

package agent

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/tokuhirom/ashron/internal/agentsmd"
	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/project"
	"github.com/tokuhirom/ashron/internal/tools"
)

const (
	instructionsHeading = "## Project instructions (AGENTS.md)"
	// instructionsFrom precedes the path of every file with instructions, in the
	// system prompt and in the messages of addInstructions.
	instructionsFrom = "Instructions from "

	nestedInstructionsNote = "They apply to the files below that directory, in addition to the general instructions. If something you have already done there does not follow them, correct it."
)

// instructionsPrompt returns the section of the system prompt with the
// instructions that apply to the whole working directory.
func instructionsPrompt() string {
	files := agentsmd.ReadAll()
	if len(files) == 0 {
		return ""
	}
	cwd, _ := os.Getwd()
	parts := []string{instructionsHeading}
	for _, f := range files {
		path := f.Path
		// Relative, because a thread works in a copy of the project elsewhere.
		if filepath.Dir(path) != project.ConfigDir() {
			if rel, err := filepath.Rel(cwd, path); err == nil {
				path = rel
			}
		}
		slog.Info("Found instructions", slog.String("path", f.Path))
		parts = append(parts, instructionsFrom+path+"\n\n"+f.Text)
	}
	return strings.Join(parts, "\n\n")
}

// addInstructions appends the instructions in directories below the working
// directory once the conversation shows that the agent works on files there.
//
// What the model already has is read off the conversation itself. So the
// instructions come back when they are needed after a compaction or /undo has
// removed them, and they are not repeated in a resumed session.
func (a *Agent) addInstructions(ctx context.Context, messages []api.Message) []api.Message {
	if a.NoInstructions {
		return messages
	}
	base := a.Dir
	if base == "" {
		var err error
		if base, err = os.Getwd(); err != nil {
			return messages
		}
	}
	base = resolveLinks(base)

	done := map[string]bool{base: true}
	loaded := map[string]bool{}
	for _, path := range nestedInstructions(messages) {
		loaded[path] = true
	}
	for _, touched := range touchedDirs(messages, base) {
		rel, err := filepath.Rel(base, resolveLinks(touched))
		if err != nil || !filepath.IsLocal(rel) {
			continue // outside the working directory
		}
		dir := base
		for _, name := range strings.Split(rel, string(filepath.Separator)) {
			dir = filepath.Join(dir, name)
			if done[dir] {
				continue
			}
			done[dir] = true
			f, ok := agentsmd.ReadDir(dir)
			if !ok {
				continue
			}
			path, err := filepath.Rel(base, f.Path)
			// A line break would make the path unrecognizable in the conversation.
			if err != nil || loaded[path] || strings.ContainsAny(path, "\r\n") {
				continue
			}
			// Instructions of dependencies are not meant for work on this project.
			if tools.IsIgnored(ctx, base, dir) {
				continue
			}
			slog.Info("Found instructions", slog.String("path", f.Path))
			messages = append(messages, api.NewSystemMessage(instructionsFrom+path+"\n\n"+nestedInstructionsNote+"\n\n"+f.Text))
		}
	}
	return messages
}

// touchedDirs returns the directories of the files that executed tool calls
// read or changed, and those that commands ran in.
func touchedDirs(messages []api.Message, base string) []string {
	var dirs []string
	open := map[string]api.ToolCall{}
	for _, m := range messages {
		for _, tc := range m.ToolCalls {
			open[tc.ID] = tc
		}
		if m.Role != "tool" {
			continue
		}
		tc, ok := open[m.ToolCallID]
		delete(open, m.ToolCallID)
		if !ok || strings.HasPrefix(m.Content, notExecuted) {
			continue
		}
		if dir := touchedDir(tc, base); dir != "" {
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

func touchedDir(tc api.ToolCall, base string) string {
	name := tc.Function.Name
	if name != "read_file" && name != "get_diagnostics" && name != "execute_command" && !IsEditTool(name) {
		return ""
	}
	var args struct {
		Path       string `json:"path"`
		WorkingDir string `json:"working_dir"`
	}
	if json.Unmarshal([]byte(tools.ResolvePaths(tc, base).Function.Arguments), &args) != nil {
		return ""
	}
	if name == "execute_command" {
		return args.WorkingDir
	}
	if args.Path == "" {
		return ""
	}
	return filepath.Dir(args.Path)
}

// nestedInstructions returns the paths of the files that addInstructions added.
func nestedInstructions(messages []api.Message) []string {
	var paths []string
	for _, m := range messages {
		if m.Role != "system" {
			continue
		}
		if rest, ok := strings.CutPrefix(m.Content, instructionsFrom); ok {
			path, _, _ := strings.Cut(rest, "\n")
			paths = append(paths, path)
		}
	}
	return paths
}

// LoadedInstructions returns the files whose instructions the model has in this
// conversation: those in the system prompt, and those that were added when the
// agent worked in their directory.
func LoadedInstructions(messages []api.Message) (general, nested []string) {
	if len(messages) > 0 && messages[0].Role == "system" {
		_, section, _ := strings.Cut(messages[0].Content, instructionsHeading+"\n")
		for line := range strings.Lines(section) {
			if path, ok := strings.CutPrefix(strings.TrimSpace(line), instructionsFrom); ok && isInstructionsFile(path) {
				general = append(general, path)
			}
		}
	}
	return general, nestedInstructions(messages)
}

func isInstructionsFile(path string) bool {
	name := filepath.Base(path)
	return name == "AGENTS.md" || name == "CLAUDE.md"
}

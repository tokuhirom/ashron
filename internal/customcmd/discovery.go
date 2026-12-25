package customcmd

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/tokuhirom/ashron/internal/project"
)

type Command struct {
	Name        string
	Description string
	Template    string
	Path        string
}

type frontmatter struct {
	Description string `yaml:"description"`
}

var nameRE = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

func Discover() []Command {
	roots := discoverRoots()
	seen := make(map[string]struct{})
	var out []Command

	for _, root := range roots {
		_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d == nil || d.IsDir() {
				return nil
			}
			if filepath.Ext(d.Name()) != ".md" {
				return nil
			}

			cmd, err := parseCommand(path)
			if err != nil {
				return nil
			}
			if _, ok := seen[cmd.Name]; ok {
				return nil
			}
			seen[cmd.Name] = struct{}{}
			out = append(out, cmd)
			return nil
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].Name < out[j].Name
	})
	return out
}

// discoverRoots returns the directories with commands. The first one that defines
// a name wins, so the project comes before the user.
func discoverRoots() []string {
	var roots []string
	for _, dir := range project.Dirs() {
		roots = append(roots, filepath.Join(dir, ".ashron", "commands"))
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		roots = append(roots, filepath.Join(dir, "ashron", "commands"))
	}
	roots = append(roots, filepath.Join(project.ConfigDir(), "commands"))

	seen := make(map[string]struct{})
	var existing []string
	for _, root := range roots {
		if root == "" {
			continue
		}
		abs := root
		if p, err := filepath.Abs(root); err == nil {
			abs = p
		}
		if _, ok := seen[abs]; ok {
			continue
		}
		seen[abs] = struct{}{}
		if st, err := os.Stat(abs); err == nil && st.IsDir() {
			existing = append(existing, abs)
		}
	}
	return existing
}

func parseCommand(path string) (Command, error) {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	if !nameRE.MatchString(name) {
		return Command{}, fmt.Errorf("invalid command name: %s", name)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		return Command{}, err
	}
	content := string(data)
	desc := "Custom command"
	template := content

	if front, body, ok := extractFrontmatter(content); ok {
		var fm frontmatter
		if err := yaml.Unmarshal([]byte(front), &fm); err == nil {
			if strings.TrimSpace(fm.Description) != "" {
				desc = strings.TrimSpace(fm.Description)
			}
		}
		template = body
	}
	template = strings.TrimSpace(template)
	if template == "" {
		return Command{}, fmt.Errorf("empty template")
	}

	if desc == "Custom command" {
		desc = firstNonEmptyLine(template)
		if desc == "" {
			desc = "Custom command"
		}
	}

	absPath := path
	if p, err := filepath.Abs(path); err == nil {
		absPath = p
	}
	return Command{
		Name:        name,
		Description: truncate(desc, 80),
		Template:    template,
		Path:        absPath,
	}, nil
}

func extractFrontmatter(content string) (front string, body string, ok bool) {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", "", false
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return strings.Join(lines[1:i], "\n"), strings.Join(lines[i+1:], "\n"), true
		}
	}
	return "", "", false
}

func firstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			return line
		}
	}
	return ""
}

func truncate(s string, maxLen int) string {
	if len(s) <= maxLen {
		return s
	}
	if maxLen <= 3 {
		return s[:maxLen]
	}
	return s[:maxLen-3] + "..."
}

var placeholderRE = regexp.MustCompile(`\$(ARGUMENTS|[1-9])`)

// Expand renders template with positional arguments.
// Supported placeholders: $ARGUMENTS, $1..$9. Arguments that no placeholder asks
// for are added at the end.
func Expand(template string, args []string) string {
	return Render(template, args, nil)
}

var shellBlockRE = regexp.MustCompile("!`([^`\n]+)`")

// Render expands a template like Expand and also replaces every !`command` in it
// with what run returns. A command in the arguments is not run. Without run,
// commands stay as they are.
func Render(template string, args []string, run func(command string) string) string {
	all := strings.Join(args, " ")
	fill := func(text string) string {
		// In one pass, so that placeholders in the arguments are left alone.
		return placeholderRE.ReplaceAllStringFunc(text, func(ref string) string {
			if ref == "$ARGUMENTS" {
				return all
			}
			if i := int(ref[1] - '1'); i < len(args) {
				return args[i]
			}
			return ""
		})
	}

	var out strings.Builder
	rest := template
	for run != nil {
		loc := shellBlockRE.FindStringSubmatchIndex(rest)
		if loc == nil {
			break
		}
		out.WriteString(fill(rest[:loc[0]]))
		out.WriteString(run(fill(rest[loc[2]:loc[3]])))
		rest = rest[loc[1]:]
	}
	out.WriteString(fill(rest))
	if all != "" && !placeholderRE.MatchString(template) {
		out.WriteString("\n\n" + all)
	}
	return out.String()
}

// ShellCommands returns the commands that Render would run.
func ShellCommands(template string) []string {
	var out []string
	for _, m := range shellBlockRE.FindAllStringSubmatch(template, -1) {
		out = append(out, m[1])
	}
	return out
}

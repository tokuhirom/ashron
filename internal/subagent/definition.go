package subagent

import (
	"fmt"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// DefaultAgent is used when a subagent is spawned without naming an agent.
const DefaultAgent = "explore"

// Definition describes a kind of subagent.
type Definition struct {
	Name        string
	Description string
	// Prompt is added to the common instructions for subagents.
	Prompt string
	// Model is the name of a configured model. Empty means the model of the
	// conversation.
	Model string
	// Edit allows the agent to change files, under the same approval rules as
	// the main agent.
	Edit bool
	// Tools restricts the agent to matching tool names, which may contain
	// wildcards. Empty means no restriction.
	Tools []string
	// Source is the file the definition comes from, or "" for a built-in one.
	Source string
}

// AllowsTool reports whether the definition lists the tool.
func (d Definition) AllowsTool(name string) bool {
	return len(d.Tools) == 0 || slices.ContainsFunc(d.Tools, func(pattern string) bool {
		ok, err := path.Match(pattern, name)
		return err == nil && ok
	})
}

func builtinDefinitions() []Definition {
	return []Definition{
		{
			Name:        DefaultAgent,
			Description: "Investigates code and the web and reports back. Cannot edit files.",
			Prompt:      "Your task is research. Finish with a self-contained report: the answer first, then the evidence as path:line references. Say what you could not determine.",
		},
		{
			Name:        "worker",
			Description: "Carries out a self-contained change, including edits and running tests.",
			Prompt:      "Your task is a change to the project. Other agents may be working in the same directory, so touch only the files your task needs. Verify the change with the project's own build or tests. Finish with what you changed, by file, and how you verified it.",
			Edit:        true,
		},
	}
}

var nameRE = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

// Discover returns the available definitions sorted by name. Files in the
// project (.ashron/agents) override those of the user
// ($XDG_CONFIG_HOME/ashron/agents), which override the built-in ones.
func Discover() []Definition {
	byName := map[string]Definition{}
	for _, d := range builtinDefinitions() {
		byName[d.Name] = d
	}
	for _, dir := range definitionDirs() {
		files, err := filepath.Glob(filepath.Join(dir, "*.md"))
		if err != nil {
			continue
		}
		for _, file := range files {
			d, err := parseDefinition(file)
			if err != nil {
				slog.Warn("Ignoring invalid agent definition", slog.String("file", file), slog.Any("error", err))
				continue
			}
			byName[d.Name] = d
		}
	}
	out := make([]Definition, 0, len(byName))
	for _, d := range byName {
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b Definition) int { return strings.Compare(a.Name, b.Name) })
	return out
}

// Find returns the definition with the given name. An empty name means
// DefaultAgent.
func Find(name string) (Definition, error) {
	if name == "" {
		name = DefaultAgent
	}
	defs := Discover()
	names := make([]string, len(defs))
	for i, d := range defs {
		if d.Name == name {
			return d, nil
		}
		names[i] = d.Name
	}
	return Definition{}, fmt.Errorf("unknown agent %q; available: %s", name, strings.Join(names, ", "))
}

func definitionDirs() []string {
	var dirs []string
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		if home, err := os.UserHomeDir(); err == nil {
			config = filepath.Join(home, ".config")
		}
	}
	if config != "" {
		dirs = append(dirs, filepath.Join(config, "ashron", "agents"))
	}
	return append(dirs, filepath.Join(".ashron", "agents"))
}

func parseDefinition(file string) (Definition, error) {
	name := strings.TrimSuffix(filepath.Base(file), ".md")
	if !nameRE.MatchString(name) {
		return Definition{}, fmt.Errorf("invalid agent name %q", name)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return Definition{}, err
	}
	content := strings.ReplaceAll(string(data), "\r\n", "\n")
	rest, ok := strings.CutPrefix(content, "---\n")
	if !ok {
		return Definition{}, fmt.Errorf("missing frontmatter")
	}
	front, body, ok := strings.Cut(rest, "\n---")
	if !ok {
		return Definition{}, fmt.Errorf("unterminated frontmatter")
	}
	var fm struct {
		Description string   `yaml:"description"`
		Model       string   `yaml:"model"`
		Edit        bool     `yaml:"edit"`
		Tools       []string `yaml:"tools"`
	}
	if err := yaml.Unmarshal([]byte(front), &fm); err != nil {
		return Definition{}, err
	}
	if strings.TrimSpace(fm.Description) == "" {
		return Definition{}, fmt.Errorf("description is required")
	}
	for _, pattern := range fm.Tools {
		if _, err := path.Match(pattern, ""); err != nil {
			return Definition{}, fmt.Errorf("invalid tool pattern %q", pattern)
		}
	}
	return Definition{
		Name:        name,
		Description: strings.Join(strings.Fields(fm.Description), " "),
		Prompt:      strings.TrimSpace(body),
		Model:       fm.Model,
		Edit:        fm.Edit,
		Tools:       fm.Tools,
		Source:      file,
	}, nil
}

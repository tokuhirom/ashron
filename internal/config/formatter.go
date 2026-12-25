package config

import (
	"fmt"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Formatter formats files after they were edited.
type Formatter struct {
	Name string
	// Command is the program and its arguments. $FILE stands for the file.
	Command []string
	// Extensions include the dot.
	Extensions []string
	// Requires are files of which one has to exist in the project.
	Requires []string
}

var (
	webExtensions = []string{".js", ".jsx", ".mjs", ".cjs", ".ts", ".tsx", ".mts", ".cts", ".html", ".css", ".scss", ".less", ".vue", ".svelte", ".json", ".jsonc", ".yaml", ".yml", ".md", ".mdx", ".graphql"}
	cExtensions   = []string{".c", ".cc", ".cpp", ".cxx", ".h", ".hh", ".hpp", ".hxx", ".ino"}
)

// builtinFormatters are used if their command is installed. Tools whose style
// is a matter of taste also need a sign that the project uses them.
var builtinFormatters = []Formatter{
	{Name: "gofmt", Command: []string{"gofmt", "-w", "$FILE"}, Extensions: []string{".go"}},
	{Name: "biome", Command: []string{"node_modules/.bin/biome", "format", "--write", "$FILE"}, Extensions: webExtensions, Requires: []string{"biome.json", "biome.jsonc"}},
	{Name: "prettier", Command: []string{"node_modules/.bin/prettier", "--write", "$FILE"}, Extensions: webExtensions},
	{Name: "ruff", Command: []string{"ruff", "format", "$FILE"}, Extensions: []string{".py", ".pyi"}, Requires: []string{"ruff.toml", ".ruff.toml"}},
	{Name: "rustfmt", Command: []string{"rustfmt", "--edition", "2021", "$FILE"}, Extensions: []string{".rs"}},
	{Name: "clang-format", Command: []string{"clang-format", "-i", "$FILE"}, Extensions: cExtensions, Requires: []string{".clang-format"}},
	{Name: "shfmt", Command: []string{"shfmt", "-w", "$FILE"}, Extensions: []string{".sh", ".bash"}, Requires: []string{".editorconfig"}},
	{Name: "terraform", Command: []string{"terraform", "fmt", "$FILE"}, Extensions: []string{".tf", ".tfvars"}},
	{Name: "zig", Command: []string{"zig", "fmt", "$FILE"}, Extensions: []string{".zig", ".zon"}},
	{Name: "dart", Command: []string{"dart", "format", "$FILE"}, Extensions: []string{".dart"}},
}

type rawFormatter struct {
	Command    []string `yaml:"command"`
	Extensions []string `yaml:"extensions"`
	Disabled   bool     `yaml:"disabled"`
}

// rawFormatters is either a boolean or a map of formatters. A map also enables
// the built-in ones.
type rawFormatters struct {
	enabled bool
	names   []string // in the order of the file
	byName  map[string]rawFormatter
}

func (f *rawFormatters) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&f.enabled)
	}
	if err := node.Decode(&f.byName); err != nil {
		return err
	}
	f.enabled = true
	for i := 0; i+1 < len(node.Content); i += 2 {
		f.names = append(f.names, node.Content[i].Value)
	}
	return nil
}

func (f rawFormatters) convert() ([]Formatter, error) {
	if !f.enabled {
		return nil, nil
	}
	var custom []Formatter
	builtin := slices.Clone(builtinFormatters)
	for _, name := range f.names {
		raw := f.byName[name]
		for _, ext := range raw.Extensions {
			if !strings.HasPrefix(ext, ".") {
				return nil, fmt.Errorf("invalid tools.formatters.%s: the extension %q must start with a dot", name, ext)
			}
		}
		i := slices.IndexFunc(builtin, func(b Formatter) bool { return b.Name == name })
		if raw.Disabled {
			if i >= 0 {
				builtin = slices.Delete(builtin, i, i+1)
			}
			continue
		}
		if i >= 0 {
			if len(raw.Command) > 0 {
				builtin[i].Command, builtin[i].Requires = raw.Command, nil
			}
			if len(raw.Extensions) > 0 {
				builtin[i].Extensions = raw.Extensions
			}
			continue
		}
		if len(raw.Command) == 0 || len(raw.Extensions) == 0 {
			return nil, fmt.Errorf("invalid tools.formatters.%s: command and extensions are required", name)
		}
		custom = append(custom, Formatter{Name: name, Command: raw.Command, Extensions: raw.Extensions})
	}
	return append(custom, builtin...), nil
}

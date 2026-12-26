package skills

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/tokuhirom/ashron/internal/project"
)

type Skill struct {
	Name        string
	Description string
	Path        string // SKILL.md absolute path
	Dir         string // skill directory absolute path
}

// Ignored is something in a skills directory that cannot be used as a skill.
type Ignored struct {
	Path   string
	Reason string
}

// maxLinkedDepth limits how far below a symbolic link skills are searched, so a
// link to a large tree such as the home directory does not stall the startup.
const maxLinkedDepth = 3

// Discover returns the usable skills, sorted by name.
func Discover() []Skill {
	found, _ := Scan()
	return found
}

// Scan returns the usable skills, sorted by name, and the ones it ignored, in the
// order they were found.
func Scan() ([]Skill, []Ignored) {
	s := scanner{
		byName: make(map[string]Skill),
		files:  make(map[string]struct{}),
	}
	for _, root := range discoverRoots() {
		s.dirs = make(map[string]struct{})
		s.walk(root, root, false, -1)
	}

	sort.Slice(s.found, func(i, j int) bool {
		return s.found[i].Name < s.found[j].Name
	})
	return s.found, s.ignored
}

type scanner struct {
	found   []Skill
	ignored []Ignored
	byName  map[string]Skill
	files   map[string]struct{} // resolved paths of the SKILL.md files seen
	dirs    map[string]struct{} // resolved paths of the directories seen in this root
}

func (s *scanner) ignore(path string, err error) {
	s.ignored = append(s.ignored, Ignored{Path: path, Reason: err.Error()})
}

// walk looks for skills in dir, whose path without links is real. inSkill is set
// below a directory with a SKILL.md: links there are the skill's own files and are
// not followed. depth is the number of levels left to descend, negative for no limit.
func (s *scanner) walk(dir, real string, inSkill bool, depth int) {
	if _, ok := s.dirs[real]; ok {
		return // a loop, or a second link to the same directory
	}
	s.dirs[real] = struct{}{}

	entries, err := os.ReadDir(dir)
	if err != nil {
		s.ignore(dir, err)
		return
	}
	for _, entry := range entries {
		if entry.Name() == "SKILL.md" && !entry.IsDir() {
			s.add(filepath.Join(dir, entry.Name()))
			inSkill = true
		}
	}

	for _, entry := range entries {
		if entry.Name() == "SKILL.md" && !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		switch {
		case entry.IsDir():
			if depth != 0 {
				s.walk(path, filepath.Join(real, entry.Name()), inSkill, depth-1)
			}
		case entry.Type()&os.ModeSymlink != 0 && !inSkill && depth != 0:
			target, err := filepath.EvalSymlinks(path)
			if err != nil {
				s.ignore(path, fmt.Errorf("broken symbolic link: %w", err))
				continue
			}
			if st, err := os.Stat(target); err != nil || !st.IsDir() {
				continue
			}
			left := maxLinkedDepth
			if depth > 0 {
				left = depth - 1
			}
			s.walk(path, target, false, left)
		}
	}
}

// add records the SKILL.md at path as a skill or as ignored.
func (s *scanner) add(path string) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		s.ignore(path, err)
		return
	}
	// Linking one skill into several skills directories is common and no mistake.
	if _, ok := s.files[real]; ok {
		return
	}
	s.files[real] = struct{}{}

	skill, err := parseSkill(path)
	if err != nil {
		s.ignore(path, err)
		return
	}
	if first, ok := s.byName[skill.Name]; ok {
		s.ignore(path, fmt.Errorf("the name %q is already used by %s", skill.Name, first.Path))
		return
	}
	s.byName[skill.Name] = skill
	s.found = append(s.found, skill)
}

// discoverRoots returns the directories with skills. The first one that defines a
// name wins, so the project comes before the user.
func discoverRoots() []string {
	var roots []string
	for _, dir := range project.Dirs() {
		for _, name := range []string{".ashron", ".agents", ".claude"} {
			roots = append(roots, filepath.Join(dir, name, "skills"))
		}
	}
	if dir, err := os.UserConfigDir(); err == nil && dir != "" {
		roots = append(roots, filepath.Join(dir, "ashron", "skills"))
	}
	// Fallback path if UserConfigDir fails in restricted environments.
	roots = append(roots, filepath.Join(project.ConfigDir(), "skills"))
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".claude", "skills"))
	}

	seen := make(map[string]struct{})
	var existing []string
	for _, root := range roots {
		if root == "" {
			continue
		}
		abs := root
		if p, err := filepath.EvalSymlinks(root); err == nil {
			abs = p // the same directory may be reachable by several paths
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

type skillFrontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

var skillNameRE = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

func parseSkill(path string) (Skill, error) {
	if st, err := os.Stat(path); err != nil {
		return Skill{}, err
	} else if !st.Mode().IsRegular() {
		return Skill{}, fmt.Errorf("not a regular file") // reading a pipe would block
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, err
	}
	front, err := extractFrontmatter(string(data))
	if err != nil {
		return Skill{}, err
	}

	var meta skillFrontmatter
	if err := yaml.Unmarshal([]byte(front), &meta); err != nil {
		return Skill{}, fmt.Errorf("parse frontmatter: %w", err)
	}
	if err := validateFrontmatter(meta); err != nil {
		return Skill{}, err
	}

	absPath := path
	if p, err := filepath.Abs(path); err == nil {
		absPath = p
	}
	dir := filepath.Dir(absPath)
	return Skill{
		Name:        meta.Name,
		Description: meta.Description,
		Path:        absPath,
		Dir:         dir,
	}, nil
}

func extractFrontmatter(content string) (string, error) {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", fmt.Errorf("missing YAML frontmatter")
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimSpace(lines[i]) == "---" {
			return strings.Join(lines[1:i], "\n"), nil
		}
	}
	return "", fmt.Errorf("unterminated YAML frontmatter")
}

func validateFrontmatter(meta skillFrontmatter) error {
	name := strings.TrimSpace(meta.Name)
	desc := strings.TrimSpace(meta.Description)
	if !skillNameRE.MatchString(name) {
		return fmt.Errorf("invalid name %q: use 1 to 64 of a-z, 0-9 and '-'", meta.Name)
	}
	lowerName := strings.ToLower(name)
	if strings.Contains(lowerName, "anthropic") || strings.Contains(lowerName, "claude") {
		return fmt.Errorf("invalid name %q: it must not contain \"claude\" or \"anthropic\"", meta.Name)
	}
	if containsXMLLikeTag(name) {
		return fmt.Errorf("skill name contains XML-like tag")
	}
	if desc == "" {
		return fmt.Errorf("description is required")
	}
	if len([]rune(desc)) > 1024 {
		return fmt.Errorf("description exceeds 1024 characters")
	}
	if containsXMLLikeTag(desc) {
		return fmt.Errorf("description must not contain both '<' and '>'")
	}
	return nil
}

func containsXMLLikeTag(s string) bool {
	if strings.Contains(s, "<") && strings.Contains(s, ">") {
		return true
	}
	return false
}

func MetadataPrompt(skills []Skill) string {
	if len(skills) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("Installed skills metadata (load SKILL.md only when relevant):\n")
	for _, sk := range skills {
		fmt.Fprintf(&sb, "- %s: %s\n", sk.Name, sk.Description)
	}
	return strings.TrimSpace(sb.String())
}

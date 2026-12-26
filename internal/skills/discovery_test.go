package skills

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestDiscover(t *testing.T) {
	tmp := t.TempDir()
	skillsRoot := filepath.Join(tmp, "ashron", "skills")
	if err := os.MkdirAll(filepath.Join(skillsRoot, "alpha"), 0755); err != nil {
		t.Fatalf("mkdir alpha: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(skillsRoot, "beta"), 0755); err != nil {
		t.Fatalf("mkdir beta: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(skillsRoot, "alpha", "SKILL.md"),
		[]byte("---\nname: alpha\ndescription: Alpha description\n---\n# Alpha"),
		0644,
	); err != nil {
		t.Fatalf("write alpha skill: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(skillsRoot, "beta", "SKILL.md"),
		[]byte("---\nname: beta\ndescription: Beta description\n---\n# Beta"),
		0644,
	); err != nil {
		t.Fatalf("write beta skill: %v", err)
	}

	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("HOME", filepath.Join(tmp, "home"))

	got := Discover()
	if len(got) != 2 {
		t.Fatalf("expected 2 skills, got %d", len(got))
	}
	if got[0].Name != "alpha" || got[1].Name != "beta" {
		t.Fatalf("unexpected skill names: %+v", got)
	}
	if got[0].Description != "Alpha description" {
		t.Fatalf("unexpected alpha description: %q", got[0].Description)
	}
}

func TestDiscoverSkipsInvalidFrontmatter(t *testing.T) {
	tmp := t.TempDir()
	skillsRoot := filepath.Join(tmp, "ashron", "skills")
	if err := os.MkdirAll(filepath.Join(skillsRoot, "bad"), 0755); err != nil {
		t.Fatalf("mkdir bad: %v", err)
	}
	if err := os.WriteFile(
		filepath.Join(skillsRoot, "bad", "SKILL.md"),
		[]byte("---\nname: BadName\ndescription: has uppercase\n---"),
		0644,
	); err != nil {
		t.Fatalf("write bad skill: %v", err)
	}
	t.Setenv("XDG_CONFIG_HOME", tmp)
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	got := Discover()
	if len(got) != 0 {
		t.Fatalf("expected invalid skill to be skipped, got %+v", got)
	}
}

func TestMetadataPrompt(t *testing.T) {
	got := MetadataPrompt([]Skill{
		{Name: "alpha", Description: "Alpha description"},
		{Name: "beta", Description: "Beta description"},
	})
	if !strings.Contains(got, "alpha: Alpha description") {
		t.Fatalf("missing alpha metadata: %q", got)
	}
	if !strings.Contains(got, "beta: Beta description") {
		t.Fatalf("missing beta metadata: %q", got)
	}
}

// skillsRoot returns an empty user skills directory and a directory outside of it.
func skillsRoot(t *testing.T) (root, outside string) {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "config"))
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Chdir(tmp)
	root = filepath.Join(tmp, "home", ".agents", "skills")
	outside = filepath.Join(tmp, "outside")
	for _, dir := range []string{root, outside} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	return root, outside
}

func writeSkill(t *testing.T, dir, name, description string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + name + "\ndescription: " + description + "\n---\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

func symlink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func names(found []Skill) []string {
	var out []string
	for _, sk := range found {
		out = append(out, sk.Name)
	}
	return out
}

func TestScanFollowsLinks(t *testing.T) {
	root, outside := skillsRoot(t)
	writeSkill(t, filepath.Join(outside, "alpha"), "alpha", "Alpha")
	writeSkill(t, filepath.Join(outside, "collection", "beta"), "beta", "Beta")
	writeSkill(t, filepath.Join(outside, "gamma"), "gamma", "Gamma")
	symlink(t, filepath.Join(outside, "alpha"), filepath.Join(root, "alpha"))
	symlink(t, filepath.Join(outside, "collection"), filepath.Join(root, "collection"))
	symlink(t, filepath.Join(outside, "gamma", "SKILL.md"), filepath.Join(root, "gamma", "SKILL.md"))
	// The same skill in a second place is not a conflict.
	symlink(t, filepath.Join(outside, "alpha"), filepath.Join(root, "..", "..", ".claude", "skills", "alpha"))
	// Loops end.
	symlink(t, root, filepath.Join(root, "loop"))
	symlink(t, outside, filepath.Join(outside, "collection", "up"))

	found, ignored := Scan()
	if got := names(found); !slices.Equal(got, []string{"alpha", "beta", "gamma"}) {
		t.Fatalf("found %v", got)
	}
	if len(ignored) != 0 {
		t.Fatalf("ignored %+v", ignored)
	}
	if want := filepath.Join(root, "alpha"); found[0].Dir != want {
		t.Fatalf("Dir = %q, want the path of the link %q", found[0].Dir, want)
	}
}

func TestScanLimitsLinks(t *testing.T) {
	root, outside := skillsRoot(t)
	writeSkill(t, filepath.Join(outside, "a", "b", "c"), "within", "Within")
	writeSkill(t, filepath.Join(outside, "a", "b", "c", "d"), "deep", "Deep")
	symlink(t, outside, filepath.Join(root, "linked"))
	// Links among the files of a skill are not skills.
	writeSkill(t, filepath.Join(root, "alpha"), "alpha", "Alpha")
	writeSkill(t, filepath.Join(filepath.Dir(outside), "other"), "other", "Other")
	symlink(t, filepath.Join(filepath.Dir(outside), "other"), filepath.Join(root, "alpha", "other"))
	symlink(t, "missing", filepath.Join(root, "alpha", "broken"))

	found, ignored := Scan()
	if got := names(found); !slices.Equal(got, []string{"alpha", "within"}) {
		t.Fatalf("found %v", got)
	}
	if len(ignored) != 0 {
		t.Fatalf("ignored %+v", ignored)
	}
}

func TestScanReportsIgnored(t *testing.T) {
	root, _ := skillsRoot(t)
	writeSkill(t, filepath.Join(root, "a-good"), "good", "Good")
	writeSkill(t, filepath.Join(root, "bad-name"), "BadName", "x")
	writeSkill(t, filepath.Join(root, "duplicate"), "good", "Another")
	writeSkill(t, filepath.Join(root, "no-description"), "no-description", "")
	writeSkill(t, filepath.Join(root, "reserved"), "claude-helper", "x")
	writeSkill(t, filepath.Join(root, "tag"), "tag", "Use <this>")
	symlink(t, "missing", filepath.Join(root, "broken"))

	found, ignored := Scan()
	if got := names(found); !slices.Equal(got, []string{"good"}) {
		t.Fatalf("found %v", got)
	}
	want := map[string]string{
		"bad-name/SKILL.md":       `invalid name "BadName"`,
		"duplicate/SKILL.md":      "already used by " + found[0].Path,
		"no-description/SKILL.md": "description is required",
		"reserved/SKILL.md":       `must not contain "claude"`,
		"tag/SKILL.md":            "description must not contain",
		"broken":                  "broken symbolic link",
	}
	if len(ignored) != len(want) {
		t.Fatalf("ignored %+v", ignored)
	}
	for _, ig := range ignored {
		rel, err := filepath.Rel(root, ig.Path)
		if err != nil {
			t.Fatal(err)
		}
		reason, ok := want[filepath.ToSlash(rel)]
		if !ok || !strings.Contains(ig.Reason, reason) {
			t.Errorf("%s: reason %q, want %q", rel, ig.Reason, reason)
		}
	}
}

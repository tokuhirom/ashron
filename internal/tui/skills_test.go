package tui

import (
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/skills"
)

func TestRenderSkillsShowsIgnored(t *testing.T) {
	m := newE2EModel(t, "http://127.0.0.1:0")
	m.availableSkills = nil
	m.ignoredSkills = []skills.Ignored{{Path: "/s/bad/SKILL.md", Reason: "parse frontmatter: yaml:\n  line 1"}}
	m.RenderSkills()
	got := strings.Join(m.displayContent, "\n")
	for _, want := range []string{"Ignored Skills:", "/s/bad/SKILL.md", "parse frontmatter: yaml: line 1"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if strings.Contains(got, "Available Skills:") || strings.Contains(got, "No skills found") {
		t.Errorf("unexpected heading in %q", got)
	}
}

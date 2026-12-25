package subagent

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDiscover(t *testing.T) {
	t.Chdir(t.TempDir())
	user := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", user)
	write := func(dir, name, content string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	userDir, projectDir := filepath.Join(user, "ashron", "agents"), filepath.Join(".ashron", "agents")
	write(userDir, "reviewer.md", "---\ndescription: from the user\n---\nold")
	write(projectDir, "reviewer.md", "---\ndescription: Reviews code\nmodel: small\ntools: [read_file, \"mcp__gh__*\"]\n---\n\nBe strict.\n")
	write(userDir, "explore.md", "---\ndescription: my explorer\n---\nx")
	write(userDir, "broken.md", "no frontmatter")
	write(userDir, "nodesc.md", "---\nedit: true\n---\nx")

	defs := map[string]Definition{}
	for _, d := range Discover() {
		defs[d.Name] = d
	}
	if len(defs) != 3 { // explore, reviewer, worker
		t.Errorf("definitions = %+v", defs)
	}
	if !defs["worker"].Edit || defs["explore"].Description != "my explorer" {
		t.Errorf("definitions = %+v", defs)
	}
	r := defs["reviewer"]
	if r.Description != "Reviews code" || r.Model != "small" || r.Prompt != "Be strict." || r.Edit {
		t.Errorf("reviewer = %+v", r)
	}
	if !r.AllowsTool("read_file") || !r.AllowsTool("mcp__gh__get") || r.AllowsTool("execute_command") {
		t.Error("the tool list is not respected")
	}
	if _, err := Find("nope"); err == nil {
		t.Error("expected an error for an unknown agent")
	}
}

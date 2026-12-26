package agentsmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func texts(files []File) string {
	var out []string
	for _, f := range files {
		out = append(out, f.Text)
	}
	return strings.Join(out, ",")
}

func TestReadAgentsMD(t *testing.T) {
	root := t.TempDir()
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	for path, content := range map[string]string{
		filepath.Join(config, "ashron", "AGENTS.md"):  "global\n",
		filepath.Join(root, "AGENTS.md"):              "outside",
		filepath.Join(root, "repo", ".git", "HEAD"):   "",
		filepath.Join(root, "repo", "AGENTS.md"):      "repo",
		filepath.Join(root, "repo", "CLAUDE.md"):      "unused",
		filepath.Join(root, "repo", "a", "CLAUDE.md"): "nested",
		filepath.Join(root, "bare", ".git", "HEAD"):   "",
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Chdir(filepath.Join(root, "repo", "a"))
	if got := texts(ReadAll()); got != "global,repo,nested" {
		t.Errorf("got %q", got)
	}
	t.Chdir(filepath.Join(root, "bare"))
	if got := texts(ReadProject()); got != "outside" {
		t.Errorf("got %q", got)
	}
}

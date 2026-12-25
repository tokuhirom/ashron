package agentsmd

import (
	"os"
	"path/filepath"
	"testing"
)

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
	if got := ReadAgentsMD(); got != "global\n\nrepo\n\nnested" {
		t.Errorf("got %q", got)
	}
	t.Chdir(filepath.Join(root, "bare"))
	if got := ReadProject(); got != "outside" {
		t.Errorf("got %q", got)
	}
}

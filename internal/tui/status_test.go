package tui

import (
	"os"
	"strings"
	"testing"

	"github.com/tokuhirom/ashron/internal/api"
)

func TestStatusListsInstructions(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := os.Mkdir("web", 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"AGENTS.md", "web/AGENTS.md", "web/a.txt"} {
		if err := os.WriteFile(path, []byte("rule"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m, _ := newLoopModel(t, toolCalls(tool("c1", "read_file", `{"path":"web/a.txt"}`)), api.Message{Content: "done"})
	m.RenderStatus()
	if out := displayed(m); !strings.Contains(out, "    AGENTS.md") || strings.Contains(out, "web/AGENTS.md") {
		t.Errorf("before:\n%s", out)
	}
	if err := runCommandLoop(m, m.SendMessage("read"), 10); err != nil {
		t.Fatal(err)
	}
	m.RenderStatus()
	if out := displayed(m); !strings.Contains(out, "    web/AGENTS.md (loaded when working there)") {
		t.Errorf("after:\n%s", out)
	}
}

package tools

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/tokuhirom/ashron/internal/config"
)

func TestBackgroundCommand(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Cleanup(StopBackgroundCommands)
	StopBackgroundCommands()
	cfg := &config.ToolsConfig{SandboxMode: "off", MaxOutputSize: 1000, CommandTimeout: time.Second}

	begin := time.Now()
	res := ExecuteCommand(t.Context(), cfg, "", jsonArgs(ExecuteCommandArgs{
		Command: "echo ready; while [ ! -e go ]; do sleep 0.05; done; echo second; sleep 60", Background: true,
	}))
	if res.Error != nil || !strings.Contains(res.Output, "ready") || !strings.Contains(res.Output, "is running") {
		t.Fatalf("got %+v", res)
	}
	id := strings.TrimSuffix(strings.Fields(strings.SplitAfter(res.Output, "background as ")[1])[0], ".")

	if out := CommandOutput(t.Context(), nil, "", `{}`).Output; !strings.Contains(out, id+" (running)") {
		t.Errorf("list = %q", out)
	}
	if err := os.WriteFile("go", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	out := CommandOutput(t.Context(), nil, "", `{"id":"`+id+`","wait_seconds":10}`).Output
	if !strings.Contains(out, "second") || strings.Contains(out, "ready") {
		t.Errorf("only new output is expected, got %q", out)
	}
	if out := StopCommand(nil, "", `{"id":"`+id+`"}`).Output; !strings.Contains(out, "was stopped") {
		t.Errorf("got %q", out)
	}
	if time.Since(begin) > 20*time.Second {
		t.Error("stopping did not kill the process")
	}
	if res := CommandOutput(t.Context(), nil, "", `{"id":"`+id+`"}`); res.Error == nil {
		t.Error("a stopped command must be gone")
	}
}

func TestBackgroundCommandThatFails(t *testing.T) {
	t.Cleanup(StopBackgroundCommands)
	cfg := &config.ToolsConfig{SandboxMode: "off", MaxOutputSize: 1000}
	res := ExecuteCommand(t.Context(), cfg, "", `{"command":"echo oops >&2; exit 3","background":true}`)
	if !strings.Contains(res.Output, "oops") || !strings.Contains(res.Output, "exit status 3") {
		t.Errorf("got %q", res.Output)
	}
}

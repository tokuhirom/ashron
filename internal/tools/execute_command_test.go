package tools

import (
	"context"
	"encoding/json"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tokuhirom/ashron/internal/config"
)

func TestBuildShellCommandSandboxOff(t *testing.T) {
	t.Parallel()

	cmd, backend, err := buildShellCommand(
		context.Background(),
		&config.ToolsConfig{SandboxMode: "off"},
		ExecuteCommandArgs{},
		"echo hello",
		"",
	)
	if err != nil {
		t.Fatalf("buildShellCommand() returned error: %v", err)
	}

	if backend != "none" {
		t.Fatalf("expected backend 'none', got %q", backend)
	}
	if !strings.HasSuffix(cmd.Path, "/sh") && cmd.Path != "sh" {
		t.Fatalf("expected command path ending with '/sh', got %q", cmd.Path)
	}
}

func TestBuildShellCommandSandboxExternal(t *testing.T) {
	t.Parallel()

	_, backend, err := buildShellCommand(context.Background(), &config.ToolsConfig{SandboxMode: "external"},
		ExecuteCommandArgs{SandboxMode: "auto"}, "echo hello", "")
	if err != nil || backend != "none" {
		t.Fatalf("got backend %q, error %v; want a plain command", backend, err)
	}
}

func TestEffectiveSandboxMode(t *testing.T) {
	t.Parallel()

	cfg := &config.ToolsConfig{SandboxMode: "auto"}

	if got := EffectiveSandboxMode(cfg, ExecuteCommandArgs{}); got != "auto" {
		t.Fatalf("expected auto, got %q", got)
	}
	if got := EffectiveSandboxMode(cfg, ExecuteCommandArgs{SandboxMode: "off"}); got != "off" {
		t.Fatalf("expected off, got %q", got)
	}
	if got := EffectiveSandboxMode(cfg, ExecuteCommandArgs{SandboxMode: "AUTO"}); got != "auto" {
		t.Fatalf("expected auto, got %q", got)
	}
	if got := EffectiveSandboxMode(cfg, ExecuteCommandArgs{SandboxMode: "invalid"}); got != "auto" {
		t.Fatalf("expected fallback to auto, got %q", got)
	}

	yoloCfg := &config.ToolsConfig{SandboxMode: "auto", Yolo: true}
	if got := EffectiveSandboxMode(yoloCfg, ExecuteCommandArgs{SandboxMode: "auto"}); got != "off" {
		t.Fatalf("expected yolo to force off, got %q", got)
	}

	for _, yolo := range []bool{false, true} {
		external := &config.ToolsConfig{SandboxMode: "external", Yolo: yolo}
		for _, override := range []string{"", "auto", "off"} {
			if got := EffectiveSandboxMode(external, ExecuteCommandArgs{SandboxMode: override}); got != "external" {
				t.Fatalf("expected external to win over %q (yolo: %v), got %q", override, yolo, got)
			}
		}
	}
}

func TestBuildDarwinSandboxProfile(t *testing.T) {
	t.Parallel()

	profile := buildDarwinSandboxProfile(`/tmp/ab"c\def`)

	if !strings.Contains(profile, `(deny default)`) {
		t.Fatalf("sandbox profile should deny default")
	}
	if !strings.Contains(profile, `(subpath "/tmp/ab\"c\\def")`) {
		t.Fatalf("working directory path should be escaped in profile: %s", profile)
	}
}

func runForTest(ctx context.Context, cfg config.ToolsConfig, command string) (string, error) {
	if cfg.CommandTimeout == 0 {
		cfg.CommandTimeout = 30 * time.Second
	}
	args, _ := json.Marshal(ExecuteCommandArgs{Command: command})
	res := ExecuteCommand(ctx, &cfg, "tc", string(args))
	return res.Output, res.Error
}

func TestExecuteCommandReportsExitStatus(t *testing.T) {
	out, err := runForTest(context.Background(), config.ToolsConfig{SandboxMode: "off"}, "echo oops; exit 3")
	if err == nil || !strings.Contains(out, "oops") || !strings.Contains(out, "exit status 3") {
		t.Fatalf("out=%q err=%v", out, err)
	}
}

func TestExecuteCommandTimeoutKillsChildren(t *testing.T) {
	start := time.Now()
	out, err := runForTest(context.Background(),
		config.ToolsConfig{SandboxMode: "off", CommandTimeout: 200 * time.Millisecond}, "echo started; sleep 30 | cat")
	if err == nil || !strings.Contains(out, "timed out") || !strings.Contains(out, "started") {
		t.Fatalf("out=%q err=%v", out, err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestExecuteCommandCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	out, err := runForTest(ctx, config.ToolsConfig{SandboxMode: "off"}, "sleep 30")
	if err == nil || !strings.Contains(out, "interrupted") || time.Since(start) > 5*time.Second {
		t.Fatalf("out=%q err=%v after %v", out, err, time.Since(start))
	}
}

func TestExecuteCommandBackgroundProcessDoesNotHang(t *testing.T) {
	start := time.Now()
	if out, _ := runForTest(context.Background(), config.ToolsConfig{SandboxMode: "off"}, "sleep 15 & echo done"); !strings.Contains(out, "done") {
		t.Fatalf("out=%q", out)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestCommandOutputKeepsHeadAndTail(t *testing.T) {
	o := newCommandOutput(1000)
	_, _ = o.Write([]byte("FIRST\n"))
	for range 1000 {
		_, _ = o.Write([]byte("filler filler\n"))
	}
	_, _ = o.Write([]byte("LAST"))
	got := o.String()
	if !strings.HasPrefix(got, "FIRST") || !strings.HasSuffix(got, "LAST") || !strings.Contains(got, "omitted") || len(got) > 1200 {
		t.Fatalf("len=%d %q", len(got), got)
	}
}

func TestLinuxSandbox(t *testing.T) {
	if err := exec.Command("bwrap", "--ro-bind", "/", "/", "true").Run(); err != nil {
		t.Skip("bwrap is not usable here")
	}
	home, workspace := t.TempDir(), t.TempDir() // both below /tmp, which the sandbox replaces
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Chdir(workspace)
	cfg := config.ToolsConfig{SandboxMode: "auto"}

	for _, tt := range []struct {
		name, command string
		ok            bool
	}{
		{"workspace is writable", "echo hi > f && cat f", true},
		{"dev and proc work", "echo x > /dev/null && test -d /proc/self", true},
		{"tmp is writable", "echo x > /tmp/f", true},
		{"tool caches are writable", `mkdir -p "$GOCACHE" && echo x > "$GOCACHE/f"`, true},
		{"home is not the workspace", `test "$HOME" != "$PWD"`, true},
		{"rest is read-only", "echo x > /etc/ashron-test", false},
	} {
		if out, err := runForTest(context.Background(), cfg, tt.command); (err == nil) != tt.ok {
			t.Errorf("%s: err=%v out=%q", tt.name, err, out)
		}
	}
}

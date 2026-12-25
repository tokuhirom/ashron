package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

const maxCommandOutputLines = 5

// cmdProgress tracks the live output of the currently running execute_command call.
var cmdProgress struct {
	mu      sync.Mutex
	command string
	lines   []string // last maxCommandOutputLines non-empty lines
}

// GetCommandProgress returns the command name and the last few output lines of
// the currently executing shell command. Returns empty values when idle.
func GetCommandProgress() (command string, lines []string) {
	cmdProgress.mu.Lock()
	defer cmdProgress.mu.Unlock()
	out := make([]string, len(cmdProgress.lines))
	copy(out, cmdProgress.lines)
	return cmdProgress.command, out
}

func setCmdProgress(command string) {
	cmdProgress.mu.Lock()
	defer cmdProgress.mu.Unlock()
	cmdProgress.command = command
	cmdProgress.lines = nil
}

func clearCmdProgress() {
	cmdProgress.mu.Lock()
	defer cmdProgress.mu.Unlock()
	cmdProgress.command = ""
	cmdProgress.lines = nil
}

func appendCmdLine(line string) {
	if strings.TrimSpace(line) == "" {
		return
	}
	cmdProgress.mu.Lock()
	defer cmdProgress.mu.Unlock()
	cmdProgress.lines = append(cmdProgress.lines, line)
	if len(cmdProgress.lines) > maxCommandOutputLines {
		cmdProgress.lines = cmdProgress.lines[len(cmdProgress.lines)-maxCommandOutputLines:]
	}
}

type ExecuteCommandArgs struct {
	Command     string `json:"command"`
	WorkingDir  string `json:"working_dir,omitempty"`
	SandboxMode string `json:"sandbox_mode,omitempty"`
	Timeout     int    `json:"timeout_seconds,omitempty"`
	Background  bool   `json:"background,omitempty"`
}

// ExecuteCommand runs a shell command until it exits, times out, or ctx is
// cancelled. In the latter two cases everything it started is killed.
func ExecuteCommand(parent context.Context, config *config.ToolsConfig, toolCallID string, argsJson string) api.ToolResult {
	result := api.ToolResult{
		ToolCallID: toolCallID,
	}

	var args ExecuteCommandArgs
	if err := json.Unmarshal([]byte(argsJson), &args); err != nil {
		slog.Error("Failed to parse tool arguments",
			slog.Any("error", err),
			slog.Any("arguments", args))
		result.Error = fmt.Errorf("invalid arguments: %w", err)
		result.Output = fmt.Sprintf("Error: Failed to parse arguments - %v", err)
		return result
	}

	command := args.Command
	workingDir := args.WorkingDir

	if strings.TrimSpace(command) == "" {
		return errorResult(toolCallID, errors.New("command is required"))
	}

	if args.Background {
		return startBackground(parent, config, toolCallID, args)
	}

	timeout := config.CommandTimeout
	if t := time.Duration(args.Timeout) * time.Second; t > 0 && (timeout <= 0 || t < timeout) {
		timeout = t
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	cmd, backend, err := buildShellCommand(ctx, config, args, command, workingDir)
	if err != nil {
		result.Error = err
		result.Output = fmt.Sprintf("Error: %v", err)
		slog.Error("failed to build command", slog.Any("error", err))
		return result
	}

	slog.Info("executing command",
		slog.String("command", command),
		slog.String("workingDir", cmd.Dir),
		slog.String("sandboxBackend", backend))

	setCmdProgress(command)
	defer clearCmdProgress()

	killProcessGroupOnCancel(cmd)
	// A background process may keep the output pipe open after the shell has
	// exited; don't wait for it forever.
	cmd.WaitDelay = 2 * time.Second

	out := newCommandOutput(config.MaxOutputSize)
	cmd.Stdout = out
	cmd.Stderr = out

	runErr := cmd.Run()
	result.Output = out.String()

	status := ""
	switch {
	case parent.Err() != nil:
		status = "interrupted by the user"
		result.Error = parent.Err()
	case ctx.Err() != nil:
		status = fmt.Sprintf("timed out after %v and was killed", timeout)
		result.Error = fmt.Errorf("command %s", status)
	case errors.Is(runErr, exec.ErrWaitDelay):
		status = "exited, but left a background process running"
	case runErr != nil:
		status = runErr.Error() // "exit status N", or why it did not start
		result.Error = runErr
	}
	if status != "" {
		result.Output = strings.TrimRight(result.Output, "\n") + "\n[command " + status + "]"
		result.Output = strings.TrimLeft(result.Output, "\n")
	} else if strings.TrimSpace(result.Output) == "" {
		result.Output = "[command succeeded with no output]"
	}

	slog.Info("Command execution finished",
		slog.String("command", command),
		slog.String("status", status),
		slog.Int("outputBytes", len(result.Output)))
	return result
}

// commandOutput collects command output within a fixed memory budget, keeping
// the beginning and the end, and feeds complete lines to the live progress view.
type commandOutput struct {
	limit   int
	head    []byte
	tail    []byte
	dropped int
	line    []byte
}

func newCommandOutput(limit int) *commandOutput {
	if limit <= 0 {
		limit = 50000
	}
	return &commandOutput{limit: limit}
}

// Write never fails. os/exec serializes calls when stdout and stderr share a writer.
func (o *commandOutput) Write(p []byte) (int, error) {
	rest := p
	if room := o.limit/2 - len(o.head); room > 0 {
		n := min(room, len(rest))
		o.head = append(o.head, rest[:n]...)
		rest = rest[n:]
	}
	o.tail = append(o.tail, rest...)
	if over := len(o.tail) - o.limit/2; over > o.limit/2 { // trim in batches
		o.tail = append(o.tail[:0], o.tail[over:]...)
		o.dropped += over
	}

	for _, b := range p {
		switch {
		case b == '\n':
			appendCmdLine(string(o.line))
			o.line = o.line[:0]
		case b == '\r': // progress bars redraw the line
			o.line = o.line[:0]
		case len(o.line) < 500:
			o.line = append(o.line, b)
		}
	}
	return len(p), nil
}

func (o *commandOutput) String() string {
	tail, dropped := o.tail, o.dropped
	if over := len(tail) - o.limit/2; over > 0 {
		tail, dropped = tail[over:], dropped+over
	}
	if dropped == 0 {
		return strings.ToValidUTF8(string(o.head)+string(tail), "\uFFFD")
	}
	return strings.ToValidUTF8(string(o.head), "") +
		fmt.Sprintf("\n\n[%d bytes of output omitted]\n\n", dropped) +
		strings.ToValidUTF8(string(tail), "")
}

func buildShellCommand(
	ctx context.Context,
	cfg *config.ToolsConfig,
	args ExecuteCommandArgs,
	command string,
	workingDir string,
) (*exec.Cmd, string, error) {
	sandboxMode := EffectiveSandboxMode(cfg, args)

	absWorkingDir, err := resolveWorkingDir(workingDir)
	if err != nil {
		return nil, "", err
	}
	workspace, err := os.Getwd()
	if err != nil {
		return nil, "", fmt.Errorf("failed to determine working directory: %w", err)
	}

	if sandboxMode == "off" {
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		cmd.Dir = absWorkingDir
		return cmd, "none", nil
	}

	switch runtime.GOOS {
	case "darwin":
		return buildDarwinSandboxCommand(ctx, command, workspace, absWorkingDir)
	case "linux":
		return buildLinuxSandboxCommand(ctx, command, workspace, absWorkingDir)
	default:
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		cmd.Dir = absWorkingDir
		return cmd, "none", nil
	}
}

func EffectiveSandboxMode(cfg *config.ToolsConfig, args ExecuteCommandArgs) string {
	if cfg.Yolo {
		return "off"
	}

	mode := strings.TrimSpace(strings.ToLower(cfg.SandboxMode))
	if mode == "" {
		mode = "auto"
	}

	override := strings.TrimSpace(strings.ToLower(args.SandboxMode))
	switch override {
	case "":
		return mode
	case "auto", "off":
		return override
	default:
		return mode
	}
}

func resolveWorkingDir(workingDir string) (string, error) {
	if workingDir == "" {
		wd, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("failed to determine working directory: %w", err)
		}
		return wd, nil
	}
	absWorkingDir, err := filepath.Abs(workingDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve working directory: %w", err)
	}
	return absWorkingDir, nil
}

func buildDarwinSandboxCommand(ctx context.Context, command, workspace, absWorkingDir string) (*exec.Cmd, string, error) {
	if _, err := exec.LookPath("sandbox-exec"); err != nil {
		return nil, "", fmt.Errorf("sandbox-exec is required on macOS but was not found in PATH")
	}

	cacheDir, env := sandboxCache()
	profile := buildDarwinSandboxProfile(workspace, absWorkingDir, cacheDir)
	cmd := exec.CommandContext(ctx, "sandbox-exec", "-p", profile, "sh", "-c", command)
	cmd.Dir = absWorkingDir
	cmd.Env = append(append(os.Environ(), "TMPDIR=/tmp"), env...)
	return cmd, "sandbox-exec", nil
}

func buildDarwinSandboxProfile(writableDirs ...string) string {
	escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`)
	var writable strings.Builder
	for _, dir := range writableDirs {
		if dir == "" {
			continue
		}
		fmt.Fprintf(&writable, "\n    (subpath \"%s\")", escape.Replace(dir))
		// The kernel matches resolved paths.
		if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
			fmt.Fprintf(&writable, "\n    (subpath \"%s\")", escape.Replace(real))
		}
	}
	return fmt.Sprintf(`(version 1)
(deny default)
(import "system.sb")
(allow process*)
(allow signal (target same-sandbox))
(allow sysctl-read)
(allow network*)
(allow file-read*)
(allow file-write*%s
    (subpath "/tmp")
    (subpath "/private/tmp")
    (subpath "/var/tmp")
    (subpath "/private/var/tmp"))`, writable.String())
}

func buildLinuxSandboxCommand(ctx context.Context, command, workspace, absWorkingDir string) (*exec.Cmd, string, error) {
	if _, err := exec.LookPath("bwrap"); err != nil {
		return nil, "", fmt.Errorf("the sandbox needs bwrap, which is not installed. Ask the user to install the bubblewrap package, or retry with sandbox_mode \"off\" (the user will be asked to approve)")
	}

	// Later mounts cover earlier ones, so the order matters: / first, then the
	// special filesystems, then the writable directories (which may be in /tmp).
	args := []string{
		"--die-with-parent",
		"--new-session",
		"--unshare-pid",
		"--ro-bind", "/", "/",
		"--proc", "/proc",
		"--dev", "/dev",
		"--tmpfs", "/tmp",
		"--tmpfs", "/var/tmp",
		"--bind", workspace, workspace,
	}
	if absWorkingDir != workspace {
		args = append(args, "--bind", absWorkingDir, absWorkingDir)
	}
	cacheDir, env := sandboxCache()
	if cacheDir != "" {
		args = append(args, "--bind", cacheDir, cacheDir)
	}
	args = append(args,
		"--chdir", absWorkingDir,
		"--setenv", "TMPDIR", "/tmp",
		"sh", "-c", command,
	)
	cmd := exec.CommandContext(ctx, "bwrap", args...)
	cmd.Dir = absWorkingDir
	cmd.Env = append(os.Environ(), env...)
	return cmd, "bwrap", nil
}

// sandboxCache returns a persistent directory that sandboxed commands may write
// to, and the environment that points build tools at it. The home directory is
// read-only in the sandbox, and tools like go and npm fail without a cache. A
// separate cache keeps sandboxed commands from tampering with the user's own.
func sandboxCache() (dir string, env []string) {
	base, err := os.UserCacheDir()
	if err != nil {
		return "", nil
	}
	dir = filepath.Join(base, "ashron", "sandbox")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		slog.Warn("Failed to create the sandbox cache directory", slog.Any("error", err))
		return "", nil
	}
	return dir, []string{
		"XDG_CACHE_HOME=" + dir,
		"GOCACHE=" + filepath.Join(dir, "go-build"),
		"GOMODCACHE=" + filepath.Join(dir, "go-mod"),
		"npm_config_cache=" + filepath.Join(dir, "npm"),
		"PIP_CACHE_DIR=" + filepath.Join(dir, "pip"),
	}
}

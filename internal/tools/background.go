package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

const (
	maxBackgroundCommands = 10
	maxOutputWait         = 60 * time.Second
)

// backgroundCommand is a command that keeps running between tool calls, such as
// a development server.
type backgroundCommand struct {
	id      int
	command string
	cancel  context.CancelFunc
	done    chan struct{} // closed when the command has exited

	mu      sync.Mutex
	limit   int
	unread  []byte
	dropped int
	news    chan struct{} // has an element when there is unread output
	status  string        // set before done is closed
}

func (c *backgroundCommand) name() string { return fmt.Sprintf("bg-%d", c.id) }

// Write keeps the newest unread output.
func (c *backgroundCommand) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.unread = append(c.unread, p...)
	if over := len(c.unread) - c.limit; over > 0 {
		c.unread = append(c.unread[:0], c.unread[over:]...)
		c.dropped += over
	}
	select {
	case c.news <- struct{}{}:
	default:
	}
	return len(p), nil
}

func (c *backgroundCommand) running() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// take returns the output since the last call, followed by the state.
func (c *backgroundCommand) take() string {
	running := c.running() // before the output, so that nothing written last is missed
	c.mu.Lock()
	defer c.mu.Unlock()
	out := strings.TrimRight(strings.ToValidUTF8(string(c.unread), "\uFFFD"), "\n")
	if c.dropped > 0 {
		out = fmt.Sprintf("[%d bytes of older output omitted]\n%s", c.dropped, out)
	}
	c.unread, c.dropped = nil, 0
	select {
	case <-c.news:
	default:
	}
	if out == "" {
		out = "[no new output]"
	}
	if running {
		return out + "\n[" + c.name() + " is running]"
	}
	return out + "\n[" + c.name() + " " + c.status + "]"
}

var background struct {
	mu     sync.Mutex
	nextID int
	cmds   map[int]*backgroundCommand
}

// startBackground starts args.Command and returns what it printed right away.
func startBackground(ctx context.Context, cfg *config.ToolsConfig, toolCallID string, args ExecuteCommandArgs) api.ToolResult {
	background.mu.Lock()
	running := 0
	for _, c := range background.cmds {
		if c.running() {
			running++
		}
	}
	background.mu.Unlock()
	if running >= maxBackgroundCommands {
		return errorResult(toolCallID, fmt.Errorf("%d background commands are already running; stop one with stop_command first", running))
	}

	// Not derived from ctx: the command outlives this call.
	runCtx, cancel := context.WithCancel(context.Background())
	cmd, _, err := buildShellCommand(runCtx, cfg, args, args.Command, args.WorkingDir)
	if err != nil {
		cancel()
		return errorResult(toolCallID, err)
	}
	limit := cfg.MaxOutputSize
	if limit <= 0 {
		limit = 50000
	}
	c := &backgroundCommand{command: args.Command, cancel: cancel, done: make(chan struct{}), limit: limit, news: make(chan struct{}, 1)}
	killProcessGroupOnCancel(cmd)
	cmd.WaitDelay = 2 * time.Second
	cmd.Stdout, cmd.Stderr = c, c
	if err := cmd.Start(); err != nil {
		cancel()
		return errorResult(toolCallID, err)
	}

	background.mu.Lock()
	if background.cmds == nil {
		background.cmds = map[int]*backgroundCommand{}
	}
	background.nextID++
	c.id = background.nextID
	background.cmds[c.id] = c
	background.mu.Unlock()

	go func() {
		err := cmd.Wait()
		switch {
		case runCtx.Err() != nil:
			c.status = "was stopped"
		case err == nil || errors.Is(err, exec.ErrWaitDelay):
			c.status = "exited with status 0"
		default:
			c.status = "exited: " + err.Error()
		}
		cancel()
		close(c.done)
	}()

	// Give it a moment: a command that fails to start usually does so at once.
	select {
	case <-ctx.Done():
	case <-c.done:
	case <-time.After(time.Second):
	}
	return api.ToolResult{ToolCallID: toolCallID, Output: fmt.Sprintf(
		"Started in the background as %s. Read its output with command_output and end it with stop_command.\n%s", c.name(), c.take())}
}

func findBackground(id string) (*backgroundCommand, error) {
	background.mu.Lock()
	defer background.mu.Unlock()
	for _, c := range background.cmds {
		if c.name() == strings.TrimSpace(id) {
			return c, nil
		}
	}
	return nil, fmt.Errorf("no background command %q", id)
}

// CommandOutput returns new output of a background command, or lists them all.
func CommandOutput(ctx context.Context, _ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	var args struct {
		ID   string `json:"id"`
		Wait int    `json:"wait_seconds"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return errorResult(toolCallID, fmt.Errorf("invalid arguments: %w", err))
	}
	if args.ID == "" {
		return api.ToolResult{ToolCallID: toolCallID, Output: listBackground()}
	}
	c, err := findBackground(args.ID)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	if wait := min(time.Duration(args.Wait)*time.Second, maxOutputWait); wait > 0 {
		select {
		case <-ctx.Done():
			return errorResult(toolCallID, ctx.Err())
		case <-c.done:
		case <-time.After(wait):
		case <-c.news:
			// Output tends to come in bursts; collect the rest of this one.
			select {
			case <-c.done:
			case <-time.After(200 * time.Millisecond):
			}
		}
	}
	return api.ToolResult{ToolCallID: toolCallID, Output: c.take()}
}

func listBackground() string {
	background.mu.Lock()
	defer background.mu.Unlock()
	if len(background.cmds) == 0 {
		return "No background commands."
	}
	cmds := make([]*backgroundCommand, 0, len(background.cmds))
	for _, c := range background.cmds {
		cmds = append(cmds, c)
	}
	sort.Slice(cmds, func(i, j int) bool { return cmds[i].id < cmds[j].id })
	lines := make([]string, len(cmds))
	for i, c := range cmds {
		state := "running"
		if !c.running() {
			state = c.status
		}
		lines[i] = fmt.Sprintf("%s (%s): %s", c.name(), state, c.command)
	}
	return strings.Join(lines, "\n")
}

// StopCommand ends a background command and returns its remaining output.
func StopCommand(_ *config.ToolsConfig, toolCallID string, argsJSON string) api.ToolResult {
	var args struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(argsJSON), &args); err != nil {
		return errorResult(toolCallID, fmt.Errorf("invalid arguments: %w", err))
	}
	c, err := findBackground(args.ID)
	if err != nil {
		return errorResult(toolCallID, err)
	}
	c.cancel()
	<-c.done // the process group was killed, and WaitDelay bounds the rest
	background.mu.Lock()
	delete(background.cmds, c.id)
	background.mu.Unlock()
	return api.ToolResult{ToolCallID: toolCallID, Output: c.take()}
}

// StopBackgroundCommands ends every background command.
func StopBackgroundCommands() {
	background.mu.Lock()
	cmds := background.cmds
	background.cmds = nil
	background.mu.Unlock()
	for _, c := range cmds {
		c.cancel()
	}
	for _, c := range cmds {
		<-c.done
	}
}

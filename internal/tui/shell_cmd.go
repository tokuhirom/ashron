package tui

import (
	"fmt"
	"os/exec"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tokuhirom/ashron/internal/tools"
)

type shellCmdMsg struct {
	run     int
	command string
	output  string
	err     error
}

// runShellCommand executes a shell command and returns its combined output as a tea.Cmd.
func (m *SimpleModel) runShellCommand(command string) tea.Cmd {
	if strings.TrimSpace(command) == "" {
		return nil
	}
	m.textarea.SetValue("")

	cmdLabel := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#04B575")).
		Bold(true).
		Render("$ " + command)
	m.AddDisplayContent(cmdLabel)

	ctx, run := m.beginRun("Running: " + command)
	execute := func() tea.Msg {
		cmd := exec.CommandContext(ctx, "sh", "-c", command)
		cmd.WaitDelay = time.Second
		out, err := cmd.CombinedOutput()
		return shellCmdMsg{run: run, command: command, output: string(out), err: err}
	}
	return tea.Batch(execute, loadingTick(run))
}

// handleShellCmdMsg renders the result of a shell command to the display and
// appends it to the conversation history as a user message so the AI can
// reference the command and its output in subsequent responses.
func (m *SimpleModel) handleShellCmdMsg(msg shellCmdMsg) {
	if msg.output != "" {
		lines := strings.Split(strings.TrimRight(msg.output, "\n"), "\n")
		for _, line := range lines {
			m.AddDisplayContent(sanitizeForDisplay(line))
		}
	}
	if msg.err != nil {
		errLine := lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF3333")).
			Render(fmt.Sprintf("exit error: %v", msg.err))
		m.AddDisplayContent(errLine)
	}
	m.AddDisplayContent("")

	// Build a user message that includes the command and its output so the AI
	// can see what was run and what it produced.
	var sb strings.Builder
	sb.WriteString("$ ")
	sb.WriteString(msg.command)
	sb.WriteString("\n")
	if msg.output != "" {
		sb.WriteString(tools.CompactToolResultForHistory("execute_command", msg.output))
	}
	if msg.err != nil {
		fmt.Fprintf(&sb, "exit error: %v\n", msg.err)
	}
	m.addUserMessage(sb.String())
}

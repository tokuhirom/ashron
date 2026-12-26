package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tokuhirom/ashron/internal/agent"
	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/customcmd"
	"github.com/tokuhirom/ashron/internal/media"
	"github.com/tokuhirom/ashron/internal/tools"
)

// submit handles the text that the user has entered.
func (m *SimpleModel) submit(input string) tea.Cmd {
	if strings.TrimSpace(input) == "" || m.waitingForApproval || m.restoring {
		return nil
	}
	if m.question != nil {
		m.textarea.SetValue("")
		return m.answerQuestion(input)
	}
	if name, rest, _ := strings.Cut(strings.TrimSpace(input), " "); name == "/threads" {
		m.textarea.SetValue("")
		return m.cmdThreads(rest)
	}
	isCommand := strings.HasPrefix(input, "/") || strings.HasPrefix(input, "!")
	if m.loading {
		if isCommand {
			m.showHint("Not now: " + errBusy.Error() + ".")
			return nil
		}
		m.queued = append(m.queued, input)
		m.textarea.SetValue("")
		return nil
	}
	switch {
	case strings.HasPrefix(input, "/"):
		return m.handleCommand(input)
	case strings.HasPrefix(input, "!"):
		return m.runShellCommand(strings.TrimPrefix(input, "!"))
	}
	m.textarea.SetValue("")
	return m.SendMessage(input)
}

// addPrompt shows a prompt and adds it to the conversation.
func (m *SimpleModel) addPrompt(input string) {
	m.announceMode()
	m.AddDisplayContent(lipgloss.NewStyle().
		Foreground(lipgloss.Color("#04B575")).
		Bold(true).
		Render("You: ") + compactUserInputForDisplay(input))
	images, err := media.Attachments(input)
	if err != nil {
		m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FFA500")).Render("! Not attached: " + err.Error()))
	}
	for _, img := range images {
		m.showHint("  attached " + img.Name)
	}
	m.AddDisplayContent("")
	m.startTurn(input)
	m.addUserMessage(input, images...)
}

// deliverQueued adds the prompts that were entered while the agent was working.
func (m *SimpleModel) deliverQueued() bool {
	queued := m.queued
	m.queued = nil
	for _, input := range queued {
		m.addPrompt(input)
	}
	return len(queued) > 0
}

// returnQueued puts undelivered prompts back into the input field.
func (m *SimpleModel) returnQueued() {
	if len(m.queued) == 0 {
		return
	}
	parts := m.queued
	if draft := m.textarea.Value(); strings.TrimSpace(draft) != "" {
		parts = append(parts, draft)
	}
	m.queued = nil
	m.textarea.SetValue(strings.Join(parts, "\n"))
	m.textarea.CursorEnd()
}

func (m *SimpleModel) renderQueued() string {
	var b strings.Builder
	for _, q := range m.queued {
		b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).
			Render("  ⏎ next: "+clipRunes(sanitizeForDisplay(oneLine(q)), max(m.width-12, 20))) + "\n")
	}
	return b.String()
}

// pendingQuestion is an ask_user call that waits for the answer.
type pendingQuestion struct {
	call api.ToolCall
	tools.Question
}

// ask shows the question of an ask_user call.
func (m *SimpleModel) ask(tc api.ToolCall) tea.Cmd {
	q, err := tools.ParseQuestion(tc.Function.Arguments)
	if err != nil {
		m.messages = append(m.messages, api.NewToolMessage(tc.ID, "Error: "+err.Error()))
		return m.continueTools()
	}
	m.question = &pendingQuestion{call: tc, Question: q}
	m.statusMsg = "Waiting for your answer"
	return notify("Ashron has a question", q.Question)
}

func (m *SimpleModel) answerQuestion(input string) tea.Cmd {
	answer := strings.TrimSpace(input)
	if len(answer) == 1 {
		if i := int(answer[0]) - '1'; i >= 0 && i < len(m.question.Options) {
			answer = m.question.Options[i]
		}
	}
	m.messages = append(m.messages, agent.AnswerQuestion(m.question.call, answer))
	m.question = nil
	m.saveSession()
	m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#04B575")).Bold(true).Render("You: ")+sanitizeForDisplay(answer), "")
	return m.continueTools()
}

// declineQuestion returns control to the user without an answer.
func (m *SimpleModel) declineQuestion() {
	m.pendingToolCalls = append([]api.ToolCall{m.question.call}, m.pendingToolCalls...)
	m.question = nil
	m.rejectPendingTools()
}

func (m *SimpleModel) renderQuestion() string {
	var b strings.Builder
	b.WriteString(lipgloss.NewStyle().Bold(true).Render(sanitizeForDisplay(m.question.Question.Question)))
	for i, o := range m.question.Options {
		fmt.Fprintf(&b, "\n  %d. %s", i+1, sanitizeForDisplay(o))
	}
	hint := "Type your answer and press Enter (Esc: don't answer)"
	if len(m.question.Options) > 0 {
		hint = "Enter a number or your own answer (Esc: don't answer)"
	}
	b.WriteString("\n" + lipgloss.NewStyle().Foreground(lipgloss.Color("#626262")).Render(hint))
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(primaryColor).
		Padding(0, 1).
		Width(max(m.width-2, 40)).
		Render(b.String()) + "\n"
}

type editorDoneMsg struct {
	path string
	err  error
}

// openEditor lets the user write the prompt in their own editor.
func (m *SimpleModel) openEditor(text string) tea.Cmd {
	editor := os.Getenv("VISUAL")
	if editor == "" {
		editor = os.Getenv("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	f, err := os.CreateTemp("", "ashron-prompt-*.md")
	if err == nil {
		_, err = f.WriteString(text)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}
	if err != nil {
		m.showError(fmt.Errorf("open editor: %w", err))
		return nil
	}
	// The variable may contain arguments, as in "code --wait".
	cmd := exec.Command("sh", "-c", editor+` "$1"`, "sh", f.Name())
	return tea.ExecProcess(cmd, func(err error) tea.Msg { return editorDoneMsg{path: f.Name(), err: err} })
}

func (m *SimpleModel) handleEditorDone(msg editorDoneMsg) {
	defer func() { _ = os.Remove(msg.path) }()
	if msg.err != nil {
		m.showError(fmt.Errorf("editor: %w", msg.err))
		return
	}
	text, err := os.ReadFile(msg.path)
	if err != nil {
		m.showError(fmt.Errorf("editor: %w", err))
		return
	}
	m.textarea.SetValue(strings.TrimRight(string(text), "\n"))
	m.textarea.CursorEnd()
}

// commandReadyMsg carries the prompt of a custom command whose shell commands
// have run.
type commandReadyMsg struct {
	run    int
	prompt string
}

// renderCustomCommand runs the shell commands in the template. They run in the
// sandbox, because the template can come with the project.
func (m *SimpleModel) renderCustomCommand(cmd customcmd.Command, args []string) tea.Cmd {
	ctx, run := m.beginRun("Preparing /" + cmd.Name)
	cfg, policy := &m.config.Tools, m.policy
	render := func() tea.Msg {
		prompt := customcmd.Render(cmd.Template, args, func(command string) string {
			raw, err := json.Marshal(tools.ExecuteCommandArgs{Command: command})
			if err != nil {
				return "[" + err.Error() + "]"
			}
			tc := api.ToolCall{Function: api.FunctionCall{Name: "execute_command", Arguments: string(raw)}}
			if reason := policy.Denied(tc); reason != "" {
				return "[not executed: " + reason + "]"
			}
			res := tools.ExecuteCommand(ctx, cfg, "", string(raw))
			return tools.CompactToolResultForHistory("execute_command", strings.TrimRight(res.Output, "\n"))
		})
		return commandReadyMsg{run: run, prompt: prompt}
	}
	return tea.Batch(render, loadingTick(run))
}

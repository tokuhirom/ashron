package tui

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tokuhirom/ashron/internal/agent"
	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/skills"
	"github.com/tokuhirom/ashron/internal/thread"
	"github.com/tokuhirom/ashron/internal/tools"
)

const threadsUsage = "Usage: /threads [show <id>|diff <id>|send <id> <message>|stop <id>|close <id>]"

func (m *SimpleModel) orchestrating() bool { return m.agent.Threads != nil }

func systemPrompt(orchestrator bool, availableSkills []skills.Skill, cfg *config.ToolsConfig) api.Message {
	if orchestrator {
		return api.NewSystemMessage(agent.OrchestratorPrompt(cfg, availableSkills))
	}
	return api.NewSystemMessage(agent.SystemPrompt(cfg, availableSkills))
}

// openThreads makes the agent an orchestrator with the threads of the session.
func (m *SimpleModel) openThreads() error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	threads, err := thread.Open(m.sess.ID, cwd)
	if err != nil {
		return err
	}
	// Subagents may be using the current agent.
	ag := *m.agent
	ag.EnableThreads(threads)
	m.agent = &ag
	tools.ConfigureThreads(threads)
	m.threads = threads.List()
	return nil
}

// closeThreads stops all threads and turns the orchestrator off. The threads
// stay part of the session.
func (m *SimpleModel) closeThreads() {
	tools.ConfigureThreads(nil)
	if !m.orchestrating() {
		return
	}
	m.agent.Threads.Shutdown()
	ag := *m.agent
	ag.DisableThreads()
	m.agent, m.threads = &ag, nil
}

// Orchestrate switches the orchestrator on or off.
func (m *SimpleModel) Orchestrate(on bool) error {
	if on == m.orchestrating() {
		return nil
	}
	if on {
		if err := m.openThreads(); err != nil {
			return err
		}
	} else {
		if n := m.agent.Threads.Running(); n > 0 {
			return fmt.Errorf("%d threads are still running; stop them first with Ctrl+C", n)
		}
		m.closeThreads()
	}
	m.sess.Orchestrator = on
	m.messages = refreshSystemPrompt(m.messages, systemPrompt(on, m.availableSkills, &m.config.Tools))
	if on {
		m.showHint("Orchestrator on: changes are delegated to parallel threads on their own branches.")
		m.showHint("/threads shows them, /orchestrate off ends this.")
	} else {
		m.showHint("Orchestrator off. The threads are kept; /orchestrate brings them back.")
	}
	return nil
}

func (m *SimpleModel) cmdOrchestrate(args []string) {
	on := true
	switch strings.Join(args, " ") {
	case "", "on":
	case "off":
		on = false
	default:
		m.showHint("Usage: /orchestrate [on|off]")
		return
	}
	if on == m.orchestrating() {
		m.showHint("Nothing to change.")
		return
	}
	if err := m.Orchestrate(on); err != nil {
		m.showError(err)
		return
	}
	m.saveSession()
}

// restoreThreads opens the threads of a session that has just been resumed. The
// session can be used without them.
func (m *SimpleModel) restoreThreads() {
	if !m.sess.Orchestrator {
		return
	}
	if err := m.openThreads(); err != nil {
		m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FFA500")).Render("! The orchestrator is off: " + err.Error()))
		return
	}
	m.messages = refreshSystemPrompt(m.messages, systemPrompt(true, m.availableSkills, &m.config.Tools))
}

// addThreadNews tells the model which threads have ended a run. With wake it
// does so only if that is a reason for the model to go on.
func (m *SimpleModel) addThreadNews(wake bool) bool {
	msg, ended := m.agent.ThreadNews(wake)
	if len(ended) == 0 {
		return false
	}
	for _, t := range ended {
		line := fmt.Sprintf("%s %s: %s", threadIcon(t.Status), threadName(t), t.Status)
		if t.Error != "" {
			line += " (" + oneLine(t.Error) + ")"
		}
		m.showHint(sanitizeForDisplay(line))
	}
	m.messages = append(m.messages, msg)
	return true
}

// handleThreadTick refreshes the list and wakes the model when a thread has
// finished while nothing else is going on.
func (m *SimpleModel) handleThreadTick() tea.Cmd {
	if !m.orchestrating() {
		return nil
	}
	m.threads = m.agent.Threads.List()
	if m.loading || m.waitingForApproval || m.question != nil || m.restoring || !m.addThreadNews(true) {
		return nil
	}
	return m.requestTurn()
}

func threadName(t thread.Snapshot) string { return fmt.Sprintf("%s (%s)", t.ID, t.Title) }

func threadIcon(s thread.Status) string {
	switch s {
	case thread.StatusRunning:
		return "▶"
	case thread.StatusFinished:
		return "✓"
	case thread.StatusFailed:
		return "✗"
	default:
		return "■"
	}
}

// renderThreads shows the threads above the input, the running ones in detail.
func (m *SimpleModel) renderThreads() string {
	var b strings.Builder
	grey := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888"))
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("#666666"))
	var idle []string
	for _, t := range m.threads {
		if t.Status != thread.StatusRunning {
			idle = append(idle, threadIcon(t.Status)+" "+t.ID)
			continue
		}
		label := clipRunes(sanitizeForDisplay(fmt.Sprintf("  %s %s: ", threadIcon(t.Status), threadName(t))), max(m.width*2/3, 20))
		activity := t.Activity
		if activity == "" {
			activity = "(starting...)"
		}
		b.WriteString(grey.Render(label) + dim.Render(clipRunes(sanitizeForDisplay(activity), m.width-lipgloss.Width(label)-2)) + "\n")
	}
	if len(idle) > 0 {
		b.WriteString(grey.Render("  "+clipRunes(strings.Join(idle, "  "), m.width-4)) + "\n")
	}
	return b.String()
}

// threadResultMsg reports a /threads command.
type threadResultMsg struct {
	text string
	diff bool
	err  error
}

// cmdThreads handles /threads. rest is what the user typed after it, so that
// messages need no quoting. It works while the model is busy.
func (m *SimpleModel) cmdThreads(rest string) tea.Cmd {
	if !m.orchestrating() {
		m.showHint("The orchestrator is off. Turn it on with /orchestrate.")
		return nil
	}
	action, rest, _ := strings.Cut(strings.TrimSpace(rest), " ")
	id, message, _ := strings.Cut(strings.TrimSpace(rest), " ")
	threads := m.agent.Threads
	if action == "" {
		m.showThreads()
		return nil
	}

	var run func() (string, error)
	switch action {
	case "show":
		run = func() (string, error) { return describeThread(threads, id) }
	case "diff":
		run = func() (string, error) { return threads.Diff(id, false) }
	case "send":
		message = strings.TrimSpace(message)
		run = func() (string, error) {
			_, err := threads.Send(id, message)
			return "Sent to " + id + ": " + message, err
		}
	case "stop":
		run = func() (string, error) { return "Stopped " + id, threads.Stop(id) }
	case "close":
		run = func() (string, error) { return threads.Close(id) }
	}
	if run == nil || id == "" || (action == "send" && message == "") {
		m.showHint(threadsUsage)
		return nil
	}
	return func() tea.Msg {
		text, err := run()
		return threadResultMsg{text: text, diff: action == "diff", err: err}
	}
}

func (m *SimpleModel) handleThreadResult(msg threadResultMsg) {
	const maxLines = 1000
	if msg.err != nil {
		m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FF3333")).Render("✗ " + sanitizeForDisplay(msg.err.Error())))
		return
	}
	text := strings.TrimRight(msg.text, "\n")
	if text == "" {
		text = "No committed changes that are not merged."
	}
	lines := strings.Split(text, "\n")
	if hidden := len(lines) - maxLines; hidden > 0 {
		lines = append(lines[:maxLines], fmt.Sprintf("... %d more lines", hidden))
	}
	if msg.diff {
		m.AddDisplayContent(renderDiff(strings.Join(lines, "\n"))...)
	} else {
		for _, line := range lines {
			m.AddDisplayContent(lipgloss.NewStyle().Width(max(m.width-4, 40)).Render(sanitizeForDisplay(line)))
		}
	}
	m.AddDisplayContent("")
}

func (m *SimpleModel) showThreads() {
	threads := m.agent.Threads.List()
	if len(threads) == 0 {
		m.showHint("There are no threads yet. Tell Ashron what you want to get done.")
		return
	}
	for _, t := range threads {
		m.AddDisplayContent(sanitizeForDisplay(fmt.Sprintf("%s %s: %s, %s", threadIcon(t.Status), threadName(t), t.Status, t.UpdatedAt.Format(time.TimeOnly))))
		m.showHint("    " + t.Branch + "  " + shortPath(t.Dir))
	}
	m.showHint(threadsUsage)
}

func describeThread(threads *thread.Manager, id string) (string, error) {
	t, err := threads.Get(id)
	if err != nil {
		return "", err
	}
	text := fmt.Sprintf("%s: %s\nBranch: %s\nDirectory: %s", threadName(t), t.Status, t.Branch, t.Dir)
	if t.Error != "" {
		text += "\nError: " + t.Error
	}
	if t.Report != "" {
		text += "\n\n" + t.Report
	} else {
		log, err := threads.Log(id)
		if err != nil {
			return "", err
		}
		lines := strings.Split(strings.TrimSpace(log), "\n")
		text += "\n\n" + strings.Join(lines[max(0, len(lines)-30):], "\n")
	}
	stat, err := threads.Diff(id, true)
	if err != nil {
		return "", err
	}
	if stat != "" {
		text += "\n\nNot merged yet:\n" + stat
	}
	return text, nil
}

// stopThreads handles Ctrl+C. It reports whether there was anything to stop.
func (m *SimpleModel) stopThreads() bool {
	if !m.orchestrating() {
		return false
	}
	n := m.agent.Threads.StopAll()
	if n == 0 {
		return false
	}
	m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FF7F50")).
		Render(fmt.Sprintf("✗ Stopped %d running thread(s). They keep their work.", n)), "")
	return true
}

// mergePreview returns what a merge_thread call would change.
func (m *SimpleModel) mergePreview(tc api.ToolCall) ([]string, error) {
	args, err := tools.ParseThreadArgs(tc.Function.Arguments)
	if err != nil {
		return nil, err
	}
	if !m.orchestrating() {
		return nil, errors.New("the orchestrator is off")
	}
	t, err := m.agent.Threads.Get(args.ID)
	if err != nil {
		return nil, err
	}
	stat, err := m.agent.Threads.Diff(args.ID, true)
	if err != nil {
		return nil, err
	}
	lines := append([]string{"    " + threadName(t)}, strings.Split(strings.TrimRight(stat, "\n"), "\n")...)
	return append(lines, "    /threads diff "+args.ID+" shows the changes in full"), nil
}

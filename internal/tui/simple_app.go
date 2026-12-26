package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"

	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/gen2brain/beeep"

	"github.com/tokuhirom/ashron/internal/agent"
	"github.com/tokuhirom/ashron/internal/agentsmd"
	"github.com/tokuhirom/ashron/internal/customcmd"
	"github.com/tokuhirom/ashron/internal/plan"
	"github.com/tokuhirom/ashron/internal/skills"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	"github.com/tokuhirom/ashron/internal/mcp"
	"github.com/tokuhirom/ashron/internal/session"
	"github.com/tokuhirom/ashron/internal/snapshot"
	"github.com/tokuhirom/ashron/internal/thread"
	"github.com/tokuhirom/ashron/internal/tools"
)

// SimpleModel represents the simplified streaming application state
type SimpleModel struct {
	// Configuration
	config              *config.Config
	currentProviderName string
	currentModelName    string
	activeContext       config.ContextConfig

	// The agent and what it is made of
	agent       *agent.Agent
	policy      *agent.Policy
	mcp         *mcp.Manager
	resultStore *tools.ResultStore

	// UI components
	textarea textarea.Model
	spinner  spinner.Model
	viewport viewport.Model

	// messages is the conversation. Only the Update goroutine touches it.
	messages []api.Message

	// UI state
	ready     bool
	loading   bool
	statusMsg string
	height    int
	width     int

	// Conversation state
	waitingForApproval bool
	pendingToolCalls   []api.ToolCall
	showApprovalDetail bool
	question           *pendingQuestion
	queued             []string // prompts entered while the agent is working

	// turns can be undone and undone can be redone; the last one is the newest.
	turns     []turn
	undone    []undoneTurn
	restoring bool // files are being restored

	// The operation in progress. run identifies it; see turnDoneMsg.
	run                int
	cancelRun          context.CancelFunc
	live               *liveState
	operationStartedAt time.Time

	commandRegistry *CommandRegistry

	// Command completion state
	showCompletion  bool
	completionIndex int

	// Display content - stores all conversation output
	displayContent []string

	// clearedAt is the length of displayContent when the screen was cleared with
	// Ctrl+L. What came before is only reachable by scrolling up.
	clearedAt int

	// Token usage tracking
	currentUsage            *api.Usage
	sessionPromptTokens     int
	sessionCompletionTokens int

	availableSkills         []skills.Skill
	ignoredSkills           []skills.Ignored
	availableCustomCommands []customcmd.Command

	// announcedMode is the mode the model was last told about.
	announcedMode agent.Mode

	// Session persistence
	sess     *session.Session
	isResume bool

	// Live subagent summaries for display, updated by a periodic tick
	subagentSummary []tools.SubagentSummary

	// threads are the threads of the orchestrator for display, updated likewise.
	threads []thread.Snapshot

	// lastKey is when the user pressed a key. typedInto is set while an approval
	// has to ignore keys, because it appeared while the user was typing.
	lastKey   time.Time
	typedInto bool

	// subagentRequests delivers tool calls of subagents and threads that need approval.
	// They are queued in subagentApprovals until the user has decided.
	subagentRequests  chan subagentApprovalMsg
	subagentApprovals []subagentApprovalMsg

	// Live output lines of the currently running execute_command call
	cmdOutputLines []string

	// scrolledToBottom is set to true once we have scrolled to the bottom after resume.
	scrolledToBottom bool

	// viewportDirty tracks whether displayContent has changed since the last SetContent call.
	viewportDirty bool

	// shownHeight is the viewport height at the last SetContent call.
	shownHeight int

	// shownLive is the streamed text included in the last SetContent call.
	shownLive string
}

// NewSimpleModel creates a new simplified application model.
// Pass a non-nil sess to resume an existing session.
func NewSimpleModel(cfg *config.Config, sess *session.Session) (*SimpleModel, error) {
	workspaceRoot, err := os.Getwd()
	if err != nil {
		workspaceRoot = "."
	}
	workspaceRoot = filepath.Clean(workspaceRoot)

	provName, provCfg, err := cfg.ActiveProvider()
	if err != nil {
		return nil, err
	}
	modelName, modelCfg, err := cfg.ActiveModel()
	if err != nil {
		return nil, err
	}
	activeCtx, err := cfg.ActiveContext()
	if err != nil {
		return nil, err
	}

	resultStore := tools.NewResultStore()
	scratchpad := tools.NewScratchpad()
	mcpManager := mcp.NewManager(cfg.MCPServers, buildVersion)
	policy := agent.NewPolicy(&cfg.Tools, workspaceRoot)
	ag := agent.New(
		api.NewClient(provCfg, modelCfg, activeCtx),
		activeCtx,
		tools.NewExecutor(&cfg.Tools, resultStore, mcpManager),
		policy,
		scratchpad,
	)
	tools.ConfigureScratchpad(scratchpad)
	ag.CanAsk = true
	if !cfg.Tools.NoSnapshots {
		ag.Snapshots = snapshot.New(workspaceRoot)
	}

	// Create UI components
	ta := textarea.New()
	ta.Placeholder = "Type your message... (Press Enter to send, /help for commands)"
	ta.ShowLineNumbers = false
	ta.CharLimit = 0 // no limit: pasted text must not be cut off silently
	ta.MaxHeight = 0
	ta.SetHeight(3)
	ta.Prompt = "❯ "
	taStyles := ta.Styles()
	taStyles.Focused.Prompt = lipgloss.NewStyle().Foreground(primaryColor)
	ta.SetStyles(taStyles)
	ta.Focus()

	sp := spinner.New()
	sp.Spinner = spinner.Dot
	sp.Style = spinnerStyle

	// Create viewport for conversation history
	vp := viewport.New(viewport.WithWidth(80), viewport.WithHeight(20))
	vp.MouseWheelEnabled = true

	isResume := sess != nil
	availableSkills, ignoredSkills := skills.Scan()
	availableCustomCommands := customcmd.Discover()

	messages := []api.Message{systemPrompt(false, availableSkills, &cfg.Tools)}
	if isResume {
		messages = refreshSystemPrompt(sess.Messages, messages[0])
	} else {
		sess = session.New(provName, modelName)
	}

	initDisplay := buildHeaderLines(&cfg.Tools)

	commandRegistry := NewCommandRegistry()

	m := &SimpleModel{
		config:                  cfg,
		currentProviderName:     provName,
		currentModelName:        modelName,
		activeContext:           *activeCtx,
		agent:                   ag,
		policy:                  policy,
		mcp:                     mcpManager,
		resultStore:             resultStore,
		live:                    &liveState{},
		subagentRequests:        make(chan subagentApprovalMsg),
		textarea:                ta,
		spinner:                 sp,
		viewport:                vp,
		messages:                messages,
		statusMsg:               "Ready",
		ready:                   true,
		commandRegistry:         commandRegistry,
		availableSkills:         availableSkills,
		ignoredSkills:           ignoredSkills,
		availableCustomCommands: availableCustomCommands,
		announcedMode:           agent.ModeDefault,
		displayContent:          initDisplay,
		sess:                    sess,
		isResume:                isResume,
	}

	ag.EnableSubagents(agent.SubagentConfig{Config: cfg, Approve: m.approveForSubagent})
	tools.ConfigureSubagents(ag.Subagents)

	if isResume {
		m.loadTurns(sess.Turns)
		m.announcedMode = lastAnnouncedMode(m.messages)
		m.restoreSessionDisplay()
		m.restoreThreads()
	}
	m.registerCustomCommands()

	return m, nil
}

// SessionID returns the current session ID.
func (m *SimpleModel) SessionID() string {
	if m.sess == nil {
		return ""
	}
	return m.sess.ID
}

// saveSession updates the session messages and writes to disk.
func (m *SimpleModel) saveSession() {
	if m.sess == nil {
		return
	}
	m.collectSteps()
	m.sess.Messages = m.messages
	m.sess.Turns = m.storedTurns()
	if err := m.sess.Save(); err != nil {
		slog.Warn("Failed to save session", "error", err)
	}
}

// restoreSessionDisplay renders past messages into displayContent.
func (m *SimpleModel) restoreSessionDisplay() {
	resumeHeader := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#7D56F4")).
		Italic(true).
		Render("── Resuming session " + m.sess.ID + " ──")
	m.displayContent = append(m.displayContent, resumeHeader, "")

	for _, msg := range m.messages {
		switch msg.Role {
		case "user":
			if msg.Content == "" {
				continue
			}
			displayInput := compactUserInputForDisplay(msg.Content)
			line := lipgloss.NewStyle().
				Foreground(lipgloss.Color("#04B575")).
				Bold(true).
				Render("You: ") + displayInput
			m.displayContent = append(m.displayContent, line, "")
		case "assistant":
			if msg.Content == "" {
				continue
			}
			label := lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FAFAFA")).
				Render("Ashron: ")
			rendered := renderMarkdown(msg.Content, m.width)
			for i, line := range strings.Split(rendered, "\n") {
				if i == 0 {
					m.displayContent = append(m.displayContent, label+line)
				} else if line != "" {
					m.displayContent = append(m.displayContent, line)
				}
			}
			m.displayContent = append(m.displayContent, "")
		}
	}

	resumeFooter := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#7D56F4")).
		Italic(true).
		Render("── End of resumed session ──")
	m.displayContent = append(m.displayContent, resumeFooter, "")
	m.viewportDirty = true
}

// switchModel switches to a named model (searching all providers).
func (m *SimpleModel) switchModel(modelName string) error {
	provName, provCfg, modelCfg, err := m.config.FindModel(modelName)
	if err != nil {
		return err
	}
	m.config.Default.Provider = provName
	m.config.Default.Model = modelName
	m.currentProviderName = provName
	m.currentModelName = modelName
	if modelCfg.Context != nil {
		m.activeContext = *modelCfg.Context
	} else {
		m.activeContext = m.config.DefaultContext
	}
	m.agent = m.agent.WithModel(api.NewClient(provCfg, modelCfg, &m.activeContext), &m.activeContext)
	m.messages = withoutResponseItems(m.messages)
	if m.sess != nil {
		m.sess.Provider, m.sess.Model = provName, modelName
	}
	return nil
}

// subagentTickMsg is sent by the periodic subagent status ticker.
type subagentTickMsg time.Time

func subagentTick() tea.Cmd {
	return tea.Tick(time.Second, func(t time.Time) tea.Msg {
		return subagentTickMsg(t)
	})
}

// loadingTickMsg is sent periodically while loading to keep the display refreshed.
type loadingTickMsg struct{ run int }

func loadingTick(run int) tea.Cmd {
	return tea.Tick(100*time.Millisecond, func(t time.Time) tea.Msg {
		return loadingTickMsg{run: run}
	})
}

// Init initializes the model
func (m *SimpleModel) Init() tea.Cmd {
	m.warnIfNoAgentsMD()
	m.viewportDirty = true
	// Initialize viewport content
	return tea.Batch(
		textarea.Blink,
		m.spinner.Tick,
		subagentTick(),
		m.nextSubagentRequest(),
		checkMCPLogins(m.mcp),
	)
}

func (m *SimpleModel) warnIfNoAgentsMD() {
	if m.isResume || len(agentsmd.ReadProject()) > 0 {
		return
	}
	m.AddDisplayContent(lipgloss.NewStyle().
		Foreground(lipgloss.Color("#FFA500")).
		Render("No AGENTS.md found. Use /init to generate one."))
}

// refreshSystemPrompt replaces the prompt stored in a session, because the date,
// configuration and AGENTS.md may have changed since.
func refreshSystemPrompt(stored []api.Message, prompt api.Message) []api.Message {
	if len(stored) > 0 && stored[0].Role == "system" {
		stored = stored[1:]
	}
	return api.RepairToolPairs(append([]api.Message{prompt}, stored...))
}

// StartNewSession saves current progress and switches to a brand new session.
func (m *SimpleModel) StartNewSession() tea.Cmd {
	m.saveSession()
	tools.CancelAllRunningSubagents()
	tools.StopBackgroundCommands()
	m.agent.Scratchpad.Clear()

	newSess := session.New(m.currentProviderName, m.currentModelName)
	m.sess = newSess
	m.isResume = false
	m.scrolledToBottom = false

	orchestrator := m.orchestrating()
	m.closeThreads()
	m.messages = []api.Message{systemPrompt(false, m.availableSkills, &m.config.Tools)}
	m.pendingToolCalls = nil
	m.turns, m.undone, m.queued, m.question = nil, nil, nil, nil
	m.policy.ResetGrants()
	m.announcedMode = agent.ModeDefault
	m.waitingForApproval = false
	m.currentUsage = nil
	m.endRun()

	m.resetDisplayHeader()

	m.saveSession()
	m.AddDisplayContent(lipgloss.NewStyle().
		Foreground(lipgloss.Color("#04B575")).
		Render("Started new session: "+newSess.ID), "")
	if orchestrator {
		if err := m.Orchestrate(true); err != nil {
			m.showError(err)
		}
		m.saveSession()
	}
	return nil
}

// Update handles messages
func (m *SimpleModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var (
		tiCmd tea.Cmd
		cmds  []tea.Cmd
	)

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		// Store window dimensions and adjust textarea width
		m.width = msg.Width
		m.height = msg.Height
		m.textarea.SetWidth(msg.Width - 2)
		m.viewport.SetWidth(msg.Width - 2)
		m.setViewportHeight(msg.Height - 8)
		// On resume, scroll to bottom once the viewport has a real size.
		if m.isResume && !m.scrolledToBottom {
			m.updateViewportContent()
			m.viewport.GotoBottom()
			m.scrolledToBottom = true
		}

	case tea.MouseMsg:
		var cmd tea.Cmd
		m.viewport, cmd = m.viewport.Update(msg)
		return m, cmd

	case tea.KeyPressMsg:
		pause := time.Since(m.lastKey)
		m.lastKey = time.Now()
		if m.waitingForApproval && m.typedInto && msg.Text != "" {
			if pause < typingPause {
				return m, nil
			}
			m.typedInto = false
		}
		if isShiftTab(msg) {
			m.toggleCollaborationMode()
			return m, nil
		}

		// Ctrl+key shortcuts
		if msg.Mod.Contains(tea.ModCtrl) {
			if m.handleSubagentApprovalKey(msg.Code) {
				return m, nil
			}
			switch msg.Code {
			case 'p':
				m.viewport.ScrollUp(1)
				return m, nil
			case 'n':
				m.viewport.ScrollDown(1)
				return m, nil
			case 'c':
				if m.restoring {
					return m, nil
				}
				if m.loading {
					m.cancelCurrentRequest()
					cancelledSubagents := tools.CancelAllRunningSubagents()
					if cancelledSubagents > 0 {
						cancelMsg := lipgloss.NewStyle().
							Foreground(lipgloss.Color("#FF7F50")).
							Render(fmt.Sprintf("✗ Cancelled %d running subagent(s)", cancelledSubagents))
						m.AddDisplayContent(cancelMsg, "")
					}
					m.stopThreads()
					m.statusMsg = "Cancelled all running operations"
				} else if m.stopThreads() {
					m.showHint("Press Ctrl+C again to exit.")
				} else {
					m.saveSession()
					return m, tea.Quit
				}
			case 'g':
				if !m.waitingForApproval {
					return m, m.openEditor(m.textarea.Value())
				}
				return m, nil
			case 'l':
				m.clearScreen()
				return m, nil
			case 'j':
				m.textarea.InsertString("\n")
				return m, nil
			}
		}

		// Escape cancels the current API request when loading
		if msg.Code == tea.KeyEsc && m.waitingForApproval {
			m.rejectPendingTools()
			return m, nil
		}
		if msg.Code == tea.KeyEsc && m.loading {
			if !m.restoring {
				m.cancelCurrentRequest()
			}
			return m, nil
		}
		if msg.Code == tea.KeyEsc && m.question != nil {
			m.declineQuestion()
			return m, nil
		}

		// Intercept navigation keys when completion popup is visible
		if m.showCompletion && m.question == nil {
			items := m.completionItems()
			switch msg.Code {
			case tea.KeyUp:
				if m.completionIndex > 0 {
					m.completionIndex--
				}
				return m, nil
			case tea.KeyDown:
				if m.completionIndex < len(items)-1 {
					m.completionIndex++
				}
				return m, nil
			case tea.KeyTab:
				if len(items) > 0 {
					prefix := m.completionArgPrefix()
					m.textarea.SetValue(prefix + items[m.completionIndex])
					m.textarea.CursorEnd()
					m.showCompletion = false
				}
				return m, nil
			case tea.KeyEsc:
				m.showCompletion = false
				return m, nil
			case tea.KeyEnter:
				if len(items) > 0 {
					prefix := m.completionArgPrefix()
					selected := prefix + items[m.completionIndex]
					m.showCompletion = false
					if strings.HasPrefix(m.textarea.Value(), "/") {
						return m, m.submit(selected)
					}
					if m.textarea.Value() == selected {
						return m, m.submit(selected) // nothing left to complete
					}
					m.textarea.SetValue(selected)
					m.textarea.CursorEnd()
					return m, nil
				}
			}
		}

		switch msg.Code {
		case tea.KeyPgUp:
			m.viewport.PageUp()
			return m, nil
		case tea.KeyPgDown:
			m.viewport.PageDown()
			return m, nil
		case tea.KeyEnter:
			if !m.waitingForApproval {
				return m, m.submit(m.textarea.Value())
			}
		default:
			// Handle tool approval with y/n
			if m.waitingForApproval && msg.Text != "" {
				switch msg.Text {
				case "y", "Y":
					m.waitingForApproval = false
					return m, m.executeNextTool()
				case "s", "S":
					m.allowPendingForSession()
					m.waitingForApproval = false
					return m, m.executeNextTool()
				case "n", "N":
					m.rejectPendingTools()
					return m, nil
				case "d", "D":
					m.showApprovalDetail = !m.showApprovalDetail
					return m, nil
				}
			}
		}

	case turnDoneMsg:
		return m, m.handleTurnDone(msg)

	case toolDoneMsg:
		return m, m.handleToolDone(msg)

	case compactDoneMsg:
		return m, m.handleCompactDone(msg)

	case restoreDoneMsg:
		m.handleRestoreDone(msg)
		return m, nil

	case editorDoneMsg:
		m.handleEditorDone(msg)
		return m, nil

	case commandReadyMsg:
		if msg.run != m.run {
			return m, nil
		}
		m.endRun()
		return m, m.SendMessage(msg.prompt)

	case spinner.TickMsg:
		var spinCmd tea.Cmd
		m.spinner, spinCmd = m.spinner.Update(msg)
		return m, spinCmd

	case loadingTickMsg:
		if msg.run != m.run {
			return m, nil // a newer operation has its own ticker
		}
		if m.loading {
			_, m.cmdOutputLines = tools.GetCommandProgress()
			return m, loadingTick(msg.run)
		}
		m.cmdOutputLines = nil
		return m, nil

	case subagentApprovalMsg:
		m.addSubagentApproval(msg)
		return m, tea.Batch(m.nextSubagentRequest(), notify("Ashron needs your approval", summarizeToolForApproval(msg.call)))

	case subagentTickMsg:
		m.dropStaleSubagentApprovals()
		m.subagentSummary = tools.GetSubagentsSummary()
		return m, tea.Batch(subagentTick(), m.handleThreadTick())

	case threadResultMsg:
		m.handleThreadResult(msg)
		return m, nil

	case mcpStatusMsg:
		m.showMCPStatus(msg.servers)
		return m, nil

	case mcpLoginNeededMsg:
		m.showMCPLoginNeeded(msg.servers)
		return m, nil

	case mcpLoginMsg:
		return m, m.showMCPLogin(msg)

	case mcpLoginDoneMsg:
		m.showMCPLoginDone(msg)
		return m, nil

	case shellCmdMsg:
		if msg.run == m.run {
			m.endRun()
			m.handleShellCmdMsg(msg)
			if m.deliverQueued() {
				return m, m.requestTurn()
			}
		}
		return m, nil
	}

	// Update textarea only when the user can freely type
	// (not while waiting for tool approval)
	if !m.waitingForApproval {
		m.textarea, tiCmd = m.textarea.Update(msg)
		cmds = append(cmds, tiCmd)
		m.updateInputMode()
		m.updateCompletionState()
	}

	return m, tea.Batch(cmds...)
}

// View renders the entire UI with conversation history and input area
func (m *SimpleModel) View() tea.View {
	if !m.ready {
		v := tea.NewView("\n  Initializing...")
		v.AltScreen = true
		return v
	}

	footer := m.renderFooter()
	completion := m.renderCompletion()

	m.setViewportHeight(m.height - lipgloss.Height(footer) - lipgloss.Height(completion) - 3)
	m.updateViewportContent()
	viewportContent := m.viewport.View() + "\n\n"

	content := lipgloss.JoinVertical(
		lipgloss.Top,
		viewportContent,
		completion,
		footer)

	v := tea.NewView(content)
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

// completionItems returns the current list of completion candidates based on textarea input.
func (m *SimpleModel) completionItems() []string {
	input := m.textarea.Value()
	if strings.HasPrefix(input, "/") {
		spaceIdx := strings.Index(input, " ")
		if spaceIdx == -1 {
			// No space yet: complete command names
			return m.commandRegistry.FilteredNames(input)
		}
		// After a space: complete arguments for the command
		cmd := input[:spaceIdx]
		argPrefix := input[spaceIdx+1:]
		switch cmd {
		case "/model":
			return m.filteredModelNames(argPrefix)
		}
		return nil
	}
	atQuery, ok := parseAtPathQuery(input)
	if !ok {
		return nil
	}
	return atPathCompletionItems(atQuery.PathPrefix)
}

// completionArgPrefix returns the prefix to prepend when inserting a completion item.
// For command completion it's empty (the item is the full value).
// For argument completion it's the command + space (e.g. "/model ").
func (m *SimpleModel) completionArgPrefix() string {
	input := m.textarea.Value()
	if strings.HasPrefix(input, "/") {
		spaceIdx := strings.Index(input, " ")
		if spaceIdx == -1 {
			return ""
		}
		return input[:spaceIdx+1]
	}
	atQuery, ok := parseAtPathQuery(input)
	if ok {
		return atQuery.InsertPrefix
	}
	return ""
}

type atPathQuery struct {
	InsertPrefix string
	PathPrefix   string
}

func parseAtPathQuery(input string) (atPathQuery, bool) {
	if input == "" {
		return atPathQuery{}, false
	}
	lastWS := strings.LastIndexFunc(input, unicode.IsSpace)
	tokenStart := lastWS + 1
	if tokenStart >= len(input) || input[tokenStart] != '@' {
		return atPathQuery{}, false
	}
	return atPathQuery{
		InsertPrefix: input[:tokenStart],
		PathPrefix:   input[tokenStart+1:],
	}, true
}

func atPathCompletionItems(pathPrefix string) []string {
	dirPart := ""
	namePrefix := pathPrefix
	if idx := strings.LastIndex(pathPrefix, "/"); idx >= 0 {
		dirPart = pathPrefix[:idx+1]
		namePrefix = pathPrefix[idx+1:]
	}

	readDirPath := "."
	if dirPart != "" {
		readDirPath = dirPart
	}
	entries, err := os.ReadDir(readDirPath)
	if err != nil {
		return nil
	}

	var items []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(namePrefix, ".") {
			continue
		}
		if !strings.HasPrefix(strings.ToLower(name), strings.ToLower(namePrefix)) {
			continue
		}
		candidate := dirPart + name
		if entry.IsDir() {
			candidate += "/"
		}
		items = append(items, "@"+escapePathForToken(candidate))
	}

	sort.Strings(items)
	return items
}

func escapePathForToken(path string) string {
	replacer := strings.NewReplacer(
		"\\", "\\\\",
		" ", "\\ ",
		"\t", "\\\t",
	)
	return replacer.Replace(path)
}

// filteredModelNames returns model names (across all providers) that match the given prefix.
func (m *SimpleModel) filteredModelNames(prefix string) []string {
	var names []string
	for _, entry := range m.config.AllModelNames() {
		if strings.HasPrefix(entry.Model, prefix) {
			names = append(names, entry.Model)
		}
	}
	sort.Strings(names)
	return names
}

// modelProvider returns the provider name for the given model alias.
func (m *SimpleModel) modelProvider(modelName string) string {
	for _, entry := range m.config.AllModelNames() {
		if entry.Model == modelName {
			return entry.Provider
		}
	}
	return ""
}

// updateInputMode switches the textarea prompt and border to reflect whether the
// user is typing a shell command (! prefix) or a normal message.
func (m *SimpleModel) updateInputMode() {
	s := m.textarea.Styles()
	if strings.HasPrefix(m.textarea.Value(), "!") {
		m.textarea.Prompt = "$ "
		s.Focused.Prompt = lipgloss.NewStyle().Foreground(shellModeColor).Bold(true)
	} else {
		m.textarea.Prompt = "❯ "
		s.Focused.Prompt = lipgloss.NewStyle().Foreground(primaryColor)
	}
	m.textarea.SetStyles(s)
}

// updateCompletionState updates the completion popup visibility based on textarea content.
func (m *SimpleModel) updateCompletionState() {
	items := m.completionItems()
	m.showCompletion = len(items) > 0 && m.question == nil
	if m.completionIndex >= len(items) {
		m.completionIndex = max(0, len(items)-1)
	}
}

// renderCompletion renders the command completion popup.
func (m *SimpleModel) renderCompletion() string {
	if !m.showCompletion {
		return ""
	}
	items := m.completionItems()
	if len(items) == 0 {
		return ""
	}

	isCommandMode := strings.HasPrefix(m.textarea.Value(), "/")
	isArgMode := isCommandMode && strings.Contains(m.textarea.Value(), " ")

	isModelArgMode := isArgMode && strings.HasPrefix(m.textarea.Value(), "/model ")

	var sb strings.Builder
	for i, item := range items {
		var line string
		if isModelArgMode {
			provider := m.modelProvider(item)
			line = fmt.Sprintf("%-20s %s", item, provider)
		} else if !isCommandMode || isArgMode {
			line = item
		} else {
			cmd, _ := m.commandRegistry.GetCommand(item)
			line = fmt.Sprintf("%-12s %s", item, cmd.Description)
		}
		if i == m.completionIndex {
			sb.WriteString(lipgloss.NewStyle().
				Background(lipgloss.Color("#7D56F4")).
				Foreground(lipgloss.Color("#FFFFFF")).
				Padding(0, 1).
				Render(line))
		} else {
			sb.WriteString(lipgloss.NewStyle().
				Foreground(lipgloss.Color("#CCCCCC")).
				Padding(0, 1).
				Render(line))
		}
		sb.WriteString("\n")
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#7D56F4")).
		Render(strings.TrimRight(sb.String(), "\n"))
}

func (m *SimpleModel) renderFooter() string {
	var b strings.Builder

	b.WriteString(m.renderThreads())
	b.WriteString(m.renderSubagents())

	// Status line above the textarea
	if m.loading {
		text, operation := m.live.snapshot()
		if text != "" {
			operation += fmt.Sprintf(" (~%d tokens)", m.agent.Context.GetTokenUsage([]api.Message{{Content: text}}))
		}
		operation = clipRunes(strings.ReplaceAll(sanitizeForDisplay(operation), "\n", " "), max(m.width-60, 20))
		elapsed := ""
		if !m.operationStartedAt.IsZero() {
			elapsed = fmt.Sprintf(" [%5.1fs]", time.Since(m.operationStartedAt).Seconds())
		}
		b.WriteString(m.spinner.View() + " " + operation + elapsed + " (Esc: cancel request, Ctrl+C: cancel all)\n")
		for _, line := range m.cmdOutputLines {
			maxLen := m.width - 4
			line = clipRunes(sanitizeForDisplay(line), maxLen)
			b.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#666666")).Render("  │ "+line) + "\n")
		}
	} else if m.waitingForApproval {
		b.WriteString(m.renderApprovalPanel())
		b.WriteString("\n")
	} else if m.question != nil {
		b.WriteString(m.renderQuestion())
	}
	b.WriteString(m.renderQueued())

	// The textarea is replaced by the approval prompt while waiting for
	// tool approval; otherwise the normal textarea is shown.
	if m.waitingForApproval {
		promptText := "[y] Approve once   [s] Allow for session   [n] Reject   [d] Toggle details"
		prompt := lipgloss.NewStyle().
			Foreground(approvalBorderColor).
			Render(promptText)
		b.WriteString(approvalPromptBorder.Render(prompt))
	} else {
		taView := m.textarea.View()
		if strings.HasPrefix(m.textarea.Value(), "!") {
			b.WriteString(shellTextareaBorder.Render(taView))
		} else {
			b.WriteString(normalTextareaBorder.Render(taView))
		}
	}

	b.WriteString("\n")
	var modeStr string
	switch m.policy.Mode() {
	case agent.ModePlan:
		modeStr = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFD700")).
			Bold(true).
			Render("PLAN") +
			lipgloss.NewStyle().
				Foreground(lipgloss.Color("#626262")).
				Italic(true).
				Render(" mode (Shift+Tab to toggle)")
	case agent.ModeAutoEdit:
		modeStr = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#04B575")).
			Bold(true).
			Render("ACCEPT EDITS") +
			lipgloss.NewStyle().
				Foreground(lipgloss.Color("#626262")).
				Italic(true).
				Render(" mode (Shift+Tab to toggle)")
	default:
		modeStr = lipgloss.NewStyle().
			Foreground(lipgloss.Color("#626262")).
			Italic(true).
			Render("DEFAULT mode (Shift+Tab to toggle)")
	}
	if m.orchestrating() {
		modeStr = lipgloss.NewStyle().Foreground(primaryColor).Bold(true).Render("ORCHESTRATOR") + " " + modeStr
	}
	b.WriteString(modeStr)

	// Always-visible status line: provider/model + session token totals + context status
	estimatedTokens, compactThreshold, autoCompact := m.agent.Context.CompactionStatus(m.messages)
	b.WriteString("\n")
	infoStyle := lipgloss.NewStyle().Foreground(lipgloss.Color("#626262")).Italic(true)

	providerModel := fmt.Sprintf("%s/%s", m.currentProviderName, m.currentModelName)
	tokenInfo := fmt.Sprintf("↑%d ↓%d", m.sessionPromptTokens, m.sessionCompletionTokens)

	if autoCompact && compactThreshold > 0 {
		// Show context fill level with color-coded indicator
		pct := estimatedTokens * 100 / compactThreshold
		if pct > 100 {
			pct = 100
		}
		colorHex := "#626262"
		label := ""
		if pct >= 90 {
			colorHex = "#FF4444"
			label = " [summarize soon]"
		} else if pct >= 80 {
			colorHex = "#FFA500"
			label = " [prune soon]"
		}
		ctxText := fmt.Sprintf(" | ctx ~%dk/%dk (%d%%)%s",
			estimatedTokens/1000, compactThreshold/1000, pct, label)
		b.WriteString(infoStyle.Render(providerModel+"  "+tokenInfo) +
			lipgloss.NewStyle().Foreground(lipgloss.Color(colorHex)).Italic(true).Render(ctxText))
	} else {
		b.WriteString(infoStyle.Render(fmt.Sprintf("%s  %s", providerModel, tokenInfo)))
	}

	return b.String()
}

func (m *SimpleModel) renderApprovalPanel() string {
	calls := m.pendingApprovalCalls()
	if len(calls) == 0 {
		return lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFA500")).
			Render("Pending approvals detected, but no non-auto-approved tool calls were found.")
	}

	var sb strings.Builder
	sb.WriteString("Approve these tool calls:\n")
	maxItems := 6
	for i, tc := range calls {
		if i >= maxItems {
			fmt.Fprintf(&sb, "  ... and %d more", len(calls)-maxItems)
			break
		}
		summary := summarizeToolForApproval(tc)
		why := approvalWhy(&m.config.Tools, tc)
		danger, reason := approvalDanger(&m.config.Tools, tc)
		if danger {
			sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#FF3333")).Bold(true).Render(fmt.Sprintf("  %d. [DANGER] %s", i+1, summary)))
			sb.WriteString("\n")
			sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#FF7F50")).Render("     reason: " + reason))
		} else {
			fmt.Fprintf(&sb, "  %d. %s", i+1, summary)
		}

		sb.WriteString("\n")
		sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#A0A0A0")).Render("     why: " + why))
		if req, outside, err := m.policy.ExternalAccess(tc); err == nil && outside {
			sb.WriteString("\n")
			sb.WriteString(lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FFCC66")).
				Render(fmt.Sprintf("     external fs access: %s %s (scope: %s)", req.Kind, req.Path, req.Scope)))
		}
		if detail := approvalInlineDetail(tc); detail != "" {
			sb.WriteString("\n")
			sb.WriteString(detail)
		} else if m.showApprovalDetail {
			sb.WriteString("\n")
			sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#808080")).Render("     args: " + sanitizeForDisplay(tc.Function.Arguments)))
		}
		if i < len(calls)-1 && i < maxItems-1 {
			sb.WriteString("\n")
		}
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#FFA500")).
		Padding(0, 1).
		Render(sb.String())
}

func (m *SimpleModel) pendingApprovalCalls() []api.ToolCall {
	calls := make([]api.ToolCall, 0, len(m.pendingToolCalls))
	for _, tc := range m.pendingToolCalls {
		if m.callNeedsApproval(tc) {
			calls = append(calls, tc)
		}
	}
	return calls
}

func summarizeToolForApproval(tc api.ToolCall) string {
	var oneLiner string
	switch tc.Function.Name {
	case "execute_command":
		var args tools.ExecuteCommandArgs
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && strings.TrimSpace(args.Command) != "" {
			oneLiner = "execute_command: " + truncateForApproval(args.Command)
		}
	case "read_file", "write_file", "list_directory", "search_and_replace", "multi_edit", "replace_range", "find_files", "grep_files":
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && strings.TrimSpace(args.Path) != "" {
			oneLiner = tc.Function.Name + ": " + truncateForApproval(args.Path)
		}
	case "read_skill":
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && strings.TrimSpace(args.Name) != "" {
			oneLiner = "read_skill: " + truncateForApproval(args.Name)
		}
	case "web_search":
		var args struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && strings.TrimSpace(args.Query) != "" {
			oneLiner = "web_search: " + truncateForApproval(args.Query)
		}
	case "fetch_url":
		var args struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && strings.TrimSpace(args.URL) != "" {
			oneLiner = "fetch_url: " + truncateForApproval(args.URL)
		}
	case tools.MergeThreadTool:
		if args, err := tools.ParseThreadArgs(tc.Function.Arguments); err == nil {
			oneLiner = tc.Function.Name + ": " + truncateForApproval(args.ID)
		}
	}

	if oneLiner == "" {
		oneLiner = tc.Function.Name
		if strings.HasPrefix(oneLiner, mcp.ToolPrefix) {
			// The user has to judge the call, and only the arguments tell what it does.
			oneLiner += " " + truncateForApproval(tc.Function.Arguments)
		}
	}
	oneLiner = strings.ReplaceAll(sanitizeForDisplay(oneLiner), "\n", " ")
	return oneLiner
}

func approvalWhy(cfg *config.ToolsConfig, tc api.ToolCall) string {
	switch tc.Function.Name {
	case "execute_command":
		var args tools.ExecuteCommandArgs
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && strings.TrimSpace(args.Command) != "" {
			mode := strings.ToLower(tools.EffectiveSandboxMode(cfg, args))
			switch mode {
			case config.SandboxOff:
				return "Runs a shell command without sandbox isolation."
			case config.SandboxExternal:
				return "Runs a shell command in the sandbox that Ashron runs in."
			}
			return "Runs a shell command in the workspace sandbox."
		}
		return "Runs a shell command."
	case "write_file":
		return "Writes file contents (diff above); existing files are backed up."
	case "search_and_replace", "multi_edit", "replace_range":
		return "Edits a file (diff above) and creates a backup first."
	case "read_file":
		return "Reads file contents."
	case "list_directory":
		return "Lists files in a directory."
	case "web_search":
		return "Sends the query to the configured search service."
	case "fetch_url":
		return "Fetches content from a remote URL."
	case tools.MergeThreadTool:
		return "Merges the changes of the thread (summary above) into your current branch."
	case "read_skill":
		return "Reads installed skill instructions."
	default:
		if strings.HasPrefix(tc.Function.Name, mcp.ToolPrefix) {
			return "Calls a tool of an external MCP server, which runs outside the sandbox."
		}
		return "Uses an internal tool."
	}
}

func approvalDanger(cfg *config.ToolsConfig, tc api.ToolCall) (bool, string) {
	switch tc.Function.Name {
	case "execute_command":
		var args tools.ExecuteCommandArgs
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
			return true, "Could not parse command arguments safely."
		}
		if strings.EqualFold(tools.EffectiveSandboxMode(cfg, args), "off") {
			return true, "Command runs without a sandbox."
		}
		return commandDanger(args.Command)
	case "write_file":
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
			return true, "Could not parse target path."
		}
		path := filepath.Clean(args.Path)
		dangerRoots := []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/boot", "/System"}
		for _, root := range dangerRoots {
			if path == root || strings.HasPrefix(path, root+"/") {
				return true, "Writes to system-managed path: " + root
			}
		}
	case "search_and_replace", "multi_edit", "replace_range":
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
			return true, "Could not parse target path."
		}
		path := filepath.Clean(args.Path)
		dangerRoots := []string{"/etc", "/usr", "/bin", "/sbin", "/lib", "/boot", "/System"}
		for _, root := range dangerRoots {
			if path == root || strings.HasPrefix(path, root+"/") {
				return true, "Edits system-managed path: " + root
			}
		}
	}
	return false, ""
}

func commandDanger(command string) (bool, string) {
	lowered := strings.ToLower(strings.TrimSpace(command))
	dangerPatterns := []struct {
		pattern string
		reason  string
	}{
		{"rm -rf", "Recursive delete detected."},
		{"git reset --hard", "Hard reset discards local changes."},
		{"mkfs", "Filesystem formatting command detected."},
		{"dd if=", "Raw disk write command detected."},
		{"shutdown", "System shutdown command detected."},
		{"reboot", "System reboot command detected."},
		{"chmod -r", "Recursive permission change detected."},
		{"chown -r", "Recursive ownership change detected."},
		{"| sh", "Piped shell execution detected."},
	}
	for _, p := range dangerPatterns {
		if strings.Contains(lowered, p.pattern) {
			return true, p.reason
		}
	}
	return false, ""
}

// approvalInlineDetail returns always-visible detail text for tools where
// showing the full content by default is important for informed approval.
// Returns "" for tools that have no special inline detail.
func approvalInlineDetail(tc api.ToolCall) string {
	switch tc.Function.Name {
	case "execute_command":
		var args tools.ExecuteCommandArgs
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
			return ""
		}
		cmd := strings.TrimSpace(args.Command)
		if cmd == "" {
			return ""
		}
		// Show each line of the command with a shell-prompt prefix.
		cmdLines := strings.Split(cmd, "\n")
		var sb strings.Builder
		for i, line := range cmdLines {
			prefix := "     $ "
			if i > 0 {
				prefix = "       "
			}
			sb.WriteString(lipgloss.NewStyle().Foreground(lipgloss.Color("#F8F8F2")).Render(prefix + sanitizeForDisplay(line)))
			if i < len(cmdLines)-1 {
				sb.WriteString("\n")
			}
		}
		return sb.String()
	}
	return ""
}

func truncateForApproval(s string) string {
	return clipRunes(strings.TrimSpace(s), 120)
}

func isShiftTab(msg tea.KeyPressMsg) bool {
	if msg.Code == tea.KeyTab && msg.Mod.Contains(tea.ModShift) {
		return true
	}
	return msg.String() == "shift+tab"
}

// toggleCollaborationMode cycles default → accept edits → plan. The model is told
// with the next message, because the conversation may be in use right now.
func (m *SimpleModel) toggleCollaborationMode() {
	next, color := agent.ModeDefault, "#626262"
	switch m.policy.Mode() {
	case agent.ModeDefault:
		next, color = agent.ModeAutoEdit, "#04B575"
	case agent.ModeAutoEdit:
		next, color = agent.ModePlan, "#FFD700"
	}
	m.policy.SetMode(next)
	m.AddDisplayContent(lipgloss.NewStyle().
		Foreground(lipgloss.Color(color)).
		Render("Mode switched: " + modeLabel(next)))
}

func modeLabel(mode agent.Mode) string {
	switch mode {
	case agent.ModeAutoEdit:
		return "ACCEPT EDITS"
	case agent.ModePlan:
		return "PLAN"
	default:
		return "DEFAULT"
	}
}

func (m *SimpleModel) announceMode() {
	mode, previous := m.policy.Mode(), m.announcedMode
	m.announcedMode = mode
	if (mode == agent.ModePlan) == (previous == agent.ModePlan) {
		return
	}
	text := planModeOff
	if mode == agent.ModePlan {
		text = planModeOn
	}
	m.messages = append(m.messages, api.NewSystemMessage(text))
}

const (
	planModeOn  = "Plan mode is on. Investigate as needed, then present a concise plan. Do not change anything until the user leaves plan mode; file edits are refused."
	planModeOff = "Plan mode is off. Carry out requests directly."
)

// lastAnnouncedMode returns the mode that a conversation tells the model about.
func lastAnnouncedMode(messages []api.Message) agent.Mode {
	for _, msg := range slices.Backward(messages) {
		if msg.Role == "system" && msg.Content == planModeOn {
			return agent.ModePlan
		}
		if msg.Role == "system" && msg.Content == planModeOff {
			break
		}
	}
	return agent.ModeDefault
}

// setViewportHeight resizes the viewport. If the end of the conversation was
// visible, it stays visible: the viewport keeps its top line when it shrinks, and
// would otherwise stop following the output when the footer grows.
func (m *SimpleModel) setViewportHeight(height int) {
	follow := m.viewport.AtBottom()
	m.viewport.SetHeight(height)
	if follow {
		m.viewport.GotoBottom()
	}
}

// updateViewportContent updates the viewport with current display content.
// It only calls SetContent when the content has changed (viewportDirty),
// to avoid resetting the scroll position on every render. After Ctrl+L the space
// below the content is filled, so that the end of it is an empty screen at first.
func (m *SimpleModel) updateViewportContent() {
	live, _ := m.live.snapshot()
	height := m.viewport.Height()
	resized := m.clearedAt > 0 && height != m.shownHeight
	if !m.viewportDirty && live == m.shownLive && !resized {
		return
	}
	follow := m.viewport.AtBottom()
	content := strings.Join(m.displayContent, "\n")
	if live != "" {
		content += "\n" + lipgloss.NewStyle().Width(max(m.width-2, 20)).Render(sanitizeForDisplay(live))
	}
	if m.clearedAt > 0 {
		before := strings.Join(m.displayContent[:m.clearedAt], "\n")
		visible := strings.Count(content, "\n") - strings.Count(before, "\n")
		content += strings.Repeat("\n", max(height-visible, 0))
	}
	m.shownLive, m.shownHeight = live, height
	if follow {
		defer m.viewport.GotoBottom()
	}
	m.viewport.SetContent(content)
	m.viewportDirty = false
}

// clearScreen empties the visible part of the conversation, like Ctrl+L in a
// shell. Everything stays in the conversation and can be read by scrolling up.
func (m *SimpleModel) clearScreen() {
	m.clearedAt = len(m.displayContent)
	m.viewportDirty = true
	m.updateViewportContent()
	m.viewport.GotoBottom()
}

// handleCommand processes slash commands
func (m *SimpleModel) handleCommand(input string) tea.Cmd {
	parts, err := parseCommandLine(input)
	if err != nil {
		errorMsg := lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF3333")).
			Render(fmt.Sprintf("Command parse error: %v", err))
		m.AddDisplayContent(errorMsg, "")
		return nil
	}
	if len(parts) == 0 {
		return nil
	}

	m.textarea.SetValue("")

	cmd, ok := m.commandRegistry.GetCommand(parts[0])
	if !ok {
		errorMsg := lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF3333")).
			Render(fmt.Sprintf("Unknown command: %s", parts[0]))
		m.AddDisplayContent(errorMsg, "")
		return nil
	}

	return cmd.Body(m.commandRegistry, m, parts[1:])
}

// RenderConfig showConfig displays current configuration
func (m *SimpleModel) RenderConfig() tea.Cmd {
	_, provCfg, _ := m.config.ActiveProvider()
	_, modelCfg, _ := m.config.ActiveModel()

	var temperature float32
	var modelStr, timeout string
	if modelCfg != nil {
		temperature = modelCfg.Temperature
		modelStr = modelCfg.Model
	}
	if provCfg != nil {
		timeout = provCfg.Timeout.String()
	}

	configData := fmt.Sprintf(`Current Configuration:
  Provider: %s
  Model alias: %s (%s)
  Temperature: %.2f
  API Timeout: %s
  Max Tokens: %d
  Auto-Compact: %v
  Sandbox Mode: %s
  YOLO Mode: %v`,
		m.currentProviderName,
		m.currentModelName,
		modelStr,
		temperature,
		timeout,
		m.activeContext.MaxTokens,
		m.activeContext.AutoCompact,
		m.config.Tools.SandboxMode,
		m.config.Tools.Yolo,
	)

	configDisplay := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render(configData)

	// Add config to display content
	lines := strings.Split(configDisplay, "\n")
	for _, line := range lines {
		m.AddDisplayContent(line)
	}
	m.AddDisplayContent("")

	return nil
}

func (m *SimpleModel) RenderStatus() tea.Cmd {
	cwd, _ := os.Getwd()
	sessionID := "(none)"
	if m.sess != nil && m.sess.ID != "" {
		sessionID = m.sess.ID
	}

	status := fmt.Sprintf(`Current Status:
  Mode: %s
  Model: %s (provider: %s)
  Working Dir: %s
  Session ID: %s
  Sandbox Mode: %s
  YOLO Mode: %v
  Auto-Approve Tools: %d
  Auto-Approve Commands: %d`,
		modeLabel(m.policy.Mode()),
		m.currentModelName,
		m.currentProviderName,
		cwd,
		sessionID,
		m.config.Tools.SandboxMode,
		m.config.Tools.Yolo,
		len(m.config.Tools.AutoApproveTools),
		len(m.config.Tools.AutoApproveCommands),
	)

	status += "\n  Instructions:"
	general, nested := agent.LoadedInstructions(m.messages)
	for _, path := range general {
		status += "\n    " + sanitizeForDisplay(path)
	}
	for _, path := range nested {
		status += "\n    " + sanitizeForDisplay(path) + " (loaded when working there)"
	}
	if len(general)+len(nested) == 0 {
		status += " (none)"
	}

	msg := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render(status)
	for _, line := range strings.Split(msg, "\n") {
		m.AddDisplayContent(line)
	}
	m.AddDisplayContent("")
	return nil
}

func (m *SimpleModel) RenderSessions(args []string) tea.Cmd {
	action := "list"
	if len(args) > 0 {
		action = strings.ToLower(args[0])
	}

	switch action {
	case "list":
		summaries, err := session.ListSummaries(30)
		if err != nil {
			errMsg := lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FF3333")).
				Render(fmt.Sprintf("Error listing sessions: %v", err))
			m.AddDisplayContent(errMsg, "")
			return nil
		}
		if len(summaries) == 0 {
			m.AddDisplayContent(lipgloss.NewStyle().
				Foreground(lipgloss.Color("#626262")).
				Render("No sessions found."))
			m.AddDisplayContent("")
			return nil
		}

		currentID := ""
		if m.sess != nil {
			currentID = m.sess.ID
		}

		var sb strings.Builder
		sb.WriteString("Recent Sessions:\n")
		for i, s := range summaries {
			marker := " "
			if s.ID == currentID {
				marker = "*"
			}
			fmt.Fprintf(&sb, "  %s %2d. %s  %s  %s/%s  %s\n", marker, i+1, s.ID, s.CreatedAt.Local().Format(time.DateTime), shortPath(s.WorkingDir), s.Model, sanitizeForDisplay(s.Title))
		}
		sb.WriteString("\nUsage: /sessions resume <id> | /sessions delete <id>")

		msg := lipgloss.NewStyle().
			Foreground(lipgloss.Color("#626262")).
			Render(sb.String())
		for _, line := range strings.Split(msg, "\n") {
			m.AddDisplayContent(line)
		}
		m.AddDisplayContent("")
		return nil

	case "resume":
		if len(args) < 2 {
			m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FF3333")).Render("Usage: /sessions resume <id>"), "")
			return nil
		}
		sess, err := session.Load(args[1])
		if err != nil {
			m.AddDisplayContent(lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FF3333")).
				Render(fmt.Sprintf("Failed to load session: %v", err)), "")
			return nil
		}

		m.closeThreads()
		m.sess = sess // before switchModel, which records the model in it
		if err := m.switchModel(sess.Model); err != nil {
			m.AddDisplayContent(lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FFA500")).
				Render(fmt.Sprintf("Warning: could not switch model to %s: %v", sess.Model, err)))
		}

		m.isResume = true
		m.messages = refreshSystemPrompt(sess.Messages, systemPrompt(false, m.availableSkills, &m.config.Tools))
		m.loadTurns(sess.Turns)
		m.announcedMode = lastAnnouncedMode(m.messages)
		m.policy.ResetGrants()
		m.pendingToolCalls = nil
		m.waitingForApproval = false
		m.endRun()
		m.resetDisplayHeader()
		m.restoreSessionDisplay()
		m.restoreThreads()
		m.viewport.GotoBottom()

		m.AddDisplayContent(lipgloss.NewStyle().
			Foreground(lipgloss.Color("#04B575")).
			Render("Resumed session: "+sess.ID), "")
		return nil

	case "delete":
		if len(args) < 2 {
			m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FF3333")).Render("Usage: /sessions delete <id>"), "")
			return nil
		}
		target := args[1]
		if m.sess != nil && target == m.sess.ID {
			m.AddDisplayContent(lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FF3333")).
				Render("Cannot delete the currently active session."), "")
			return nil
		}
		closed, err := thread.Discard(target)
		for _, line := range closed {
			m.showHint(line)
		}
		if err != nil {
			m.showError(fmt.Errorf("the session is kept, because its threads could not be closed: %w", err))
			return nil
		}
		if err := session.Delete(target); err != nil {
			m.AddDisplayContent(lipgloss.NewStyle().
				Foreground(lipgloss.Color("#FF3333")).
				Render(fmt.Sprintf("Failed to delete session: %v", err)), "")
			return nil
		}
		m.AddDisplayContent(lipgloss.NewStyle().
			Foreground(lipgloss.Color("#04B575")).
			Render("Deleted session: "+target), "")
		return nil

	default:
		m.AddDisplayContent(lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF3333")).
			Render("Usage: /sessions [list|resume <id>|delete <id>]"), "")
		return nil
	}
}

func (m *SimpleModel) RenderTools() tea.Cmd {
	defs := tools.GetBuiltinTools()
	for _, st := range m.mcp.Status() {
		for _, name := range st.Tools {
			defs = append(defs, api.Tool{Function: api.FunctionDef{Name: name}})
		}
	}
	var sb strings.Builder
	sb.WriteString("Available Tools and Approval Policy:\n")
	for _, d := range defs {
		name := d.Function.Name
		if tools.IsThreadTool(name) && !m.orchestrating() {
			continue
		}
		policy := "asks for approval"
		switch {
		case name == "execute_command" && !m.config.Tools.Yolo:
			policy = fmt.Sprintf("asks, except for %d command rule(s)", len(m.config.Tools.AutoApproveCommands))
		case m.policy.AutoApproved(api.ToolCall{Function: api.FunctionCall{Name: name, Arguments: `{"path":"example"}`}}):
			policy = "auto-approved"
		}
		fmt.Fprintf(&sb, "  - %s: %s\n", name, policy)
	}

	msg := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render(sb.String())
	for _, line := range strings.Split(msg, "\n") {
		m.AddDisplayContent(line)
	}
	m.AddDisplayContent("")
	return nil
}

func (m *SimpleModel) RenderCustomCommands() tea.Cmd {
	if len(m.availableCustomCommands) == 0 {
		m.AddDisplayContent(lipgloss.NewStyle().
			Foreground(lipgloss.Color("#626262")).
			Render("No custom commands found. Add *.md files under .ashron/commands or $XDG_CONFIG_HOME/ashron/commands."), "")
		return nil
	}

	var sb strings.Builder
	sb.WriteString("Custom Slash Commands:\n")
	for _, cmd := range m.availableCustomCommands {
		fmt.Fprintf(&sb, "  /%s - %s\n    %s\n", cmd.Name, cmd.Description, cmd.Path)
	}
	msg := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render(sb.String())
	for _, line := range strings.Split(msg, "\n") {
		m.AddDisplayContent(line)
	}
	m.AddDisplayContent("")
	return nil
}

func (m *SimpleModel) RenderSkills() tea.Cmd {
	if len(m.availableSkills) == 0 && len(m.ignoredSkills) == 0 {
		msg := lipgloss.NewStyle().
			Foreground(lipgloss.Color("#626262")).
			Render("No skills found. Add them under .ashron/skills, .agents/skills or $XDG_CONFIG_HOME/ashron/skills.")
		m.AddDisplayContent(msg, "")
		return nil
	}

	var sb strings.Builder
	if len(m.availableSkills) > 0 {
		sb.WriteString("Available Skills:\n")
	}
	for _, skill := range m.availableSkills {
		if skill.Description != "" {
			fmt.Fprintf(&sb, "  - %s: %s\n    %s\n", skill.Name, skill.Description, skill.Path)
		} else {
			fmt.Fprintf(&sb, "  - %s\n    %s\n", skill.Name, skill.Path)
		}
	}
	if len(m.ignoredSkills) > 0 {
		sb.WriteString("Ignored Skills:\n")
	}
	for _, skill := range m.ignoredSkills {
		// Parse errors can span lines.
		reason := strings.Join(strings.Fields(skill.Reason), " ")
		fmt.Fprintf(&sb, "  - %s\n    %s\n", skill.Path, reason)
	}

	msg := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render(sb.String())
	for _, line := range strings.Split(msg, "\n") {
		m.AddDisplayContent(line)
	}
	m.AddDisplayContent("")
	return nil
}

func (m *SimpleModel) registerCustomCommands() {
	for _, cc := range m.availableCustomCommands {
		custom := cc
		m.commandRegistry.Register(Command{
			Name:        "/" + custom.Name,
			Description: "Custom: " + custom.Description,
			Body: func(_ *CommandRegistry, model *SimpleModel, args []string) tea.Cmd {
				return model.runCustomCommand(custom, args)
			},
		})
	}
}

func (m *SimpleModel) runCustomCommand(cmd customcmd.Command, args []string) tea.Cmd {
	if commands := customcmd.ShellCommands(cmd.Template); len(commands) > 0 {
		m.showHint(fmt.Sprintf("↪ /%s (%s)", cmd.Name, cmd.Path))
		for _, c := range commands {
			m.showHint("  $ " + c)
		}
		return m.renderCustomCommand(cmd, args)
	}
	expanded := customcmd.Expand(cmd.Template, args)
	if strings.TrimSpace(expanded) == "" {
		m.AddDisplayContent(lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF3333")).
			Render("Custom command produced empty prompt: /"+cmd.Name), "")
		return nil
	}

	label := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render(fmt.Sprintf("↪ /%s (%s)", cmd.Name, cmd.Path))
	m.AddDisplayContent(label)
	return m.SendMessage(expanded)
}

func (m *SimpleModel) resetDisplayHeader() {
	m.displayContent = buildHeaderLines(&m.config.Tools)
	m.clearedAt = 0
	m.viewportDirty = true
}

func buildHeaderLines(cfg *config.ToolsConfig) []string {
	welcomeMsg := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#7D56F4")).
		Bold(true).
		Render("🤖 Ashron - AI Coding Assistant")
	versionMsg := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render(buildInfoLine())
	helpMsg := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render("Type /help for available commands")

	lines := []string{welcomeMsg, versionMsg, helpMsg}
	if cfg.Yolo {
		text := "YOLO MODE ENABLED: sandbox disabled and tools auto-approved"
		if tools.EffectiveSandboxMode(cfg, tools.ExecuteCommandArgs{}) == config.SandboxExternal {
			text = "YOLO MODE ENABLED: tools auto-approved, only the sandbox around Ashron limits them"
		}
		yoloMsg := lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF3333")).
			Bold(true).
			Render(text)
		lines = append(lines, yoloMsg)
	}
	lines = append(lines, "")
	return lines
}

// Helper functions for managing messages
func (m *SimpleModel) addUserMessage(content string, images ...api.Image) {
	msg := api.NewUserMessage(content)
	msg.Images = images
	m.messages = append(m.messages, msg)
	// Persist immediately so interrupted requests are resumable.
	m.saveSession()
}

func needsApproval(policy *agent.Policy, tc api.ToolCall) bool {
	return policy.Denied(tc) == "" && !policy.AutoApproved(tc)
}

func (m *SimpleModel) callNeedsApproval(tc api.ToolCall) bool { return needsApproval(m.policy, tc) }

// typingPause is how long the user has to rest before a key answers an approval
// that appeared while they were typing.
const typingPause = time.Second

func (m *SimpleModel) needsApproval() bool {
	return slices.ContainsFunc(m.pendingToolCalls, m.callNeedsApproval)
}

func (m *SimpleModel) askForApproval() {
	m.waitingForApproval = true
	m.typedInto = time.Since(m.lastKey) < typingPause
	m.showApprovalDetail = false
	m.statusMsg = "Approve? [y] once  [s] for this session  [n] reject  [d] details"
	m.viewport.GotoBottom()
}

// allowPendingForSession remembers the approval of the pending calls.
func (m *SimpleModel) allowPendingForSession() {
	for _, tc := range m.pendingApprovalCalls() {
		m.allowForSession(m.policy, tc)
	}
}

// rejectPendingTools rejects the whole batch and returns control to the user.
func (m *SimpleModel) rejectPendingTools() {
	for _, tc := range m.pendingToolCalls {
		_, msg := agent.RejectTool(tc)
		m.messages = append(m.messages, msg)
	}
	m.pendingToolCalls = nil
	m.waitingForApproval = false
	m.statusMsg = "Tool calls rejected"
	m.AddDisplayContent(lipgloss.NewStyle().
		Foreground(lipgloss.Color("#FF3333")).
		Render("✗ Rejected. Tell Ashron what to do instead."), "")
	m.returnQueued()
	m.saveSession()
}

const initPrompt = `Create an AGENTS.md file in the working directory, or improve the existing one. It is given to coding agents that work on this repository.

Investigate first: read the README, the build and dependency files, the CI configuration and the main source directories.

Include only what an agent would not find out quickly on its own:
- the exact commands to build, lint, run all tests and run a single test
- the architecture that takes reading several files to understand
- conventions and pitfalls specific to this repository

Keep it short. No generic advice, no file listings, and nothing you did not verify in the repository. Keep correct information that is already in the file.`

// InitProject lets the model write AGENTS.md.
func (m *SimpleModel) InitProject() tea.Cmd {
	return m.SendMessage(initPrompt)
}

// notify returns a command that sends a desktop notification.
func notify(title, text string) tea.Cmd {
	text = clipRunes(strings.Join(strings.Fields(sanitizeForDisplay(text)), " "), 100)
	return func() tea.Msg {
		if err := beeep.Notify(title, text, ""); err != nil {
			slog.Debug("Failed to send notification", "error", err)
		}
		return nil
	}
}

func (m *SimpleModel) savePlanIfNeeded(content string) {
	if m.policy.Mode() != agent.ModePlan {
		return
	}
	if strings.TrimSpace(content) == "" {
		return
	}

	sessionID := ""
	if m.sess != nil {
		sessionID = m.sess.ID
	}
	path, err := plan.Save(sessionID, content)
	if err != nil {
		slog.Warn("Failed to save plan", "error", err)
		return
	}

	m.AddDisplayContent(lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render("Plan saved: " + path))
}

// AddDisplayContent appends content to displayContent and automatically scrolls to bottom
func (m *SimpleModel) AddDisplayContent(content ...string) {
	m.displayContent = append(m.displayContent, content...)
	m.viewportDirty = true
	m.updateViewportContent()
	m.viewport.GotoBottom()
}

// Close stops MCP servers, subagents and background commands.
func (m *SimpleModel) Close() {
	m.closeThreads()
	tools.CancelAllRunningSubagents()
	tools.StopBackgroundCommands()
	m.mcp.Close()
	m.agent.Snapshots.Close()
}

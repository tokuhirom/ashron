package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tokuhirom/ashron/internal/agent"
	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/tools"
)

// All conversation state is owned by the Update goroutine. Commands work on
// copies and report back with one of the messages below. Each carries the run
// it belongs to, so that results arriving after a cancellation are ignored.

// turnDoneMsg reports one model reply, or why there is none.
type turnDoneMsg struct {
	run        int
	messages   []api.Message
	completion *api.Completion
	notices    []string
	compacted  bool
	err        error
}

// toolDoneMsg reports one executed tool call.
type toolDoneMsg struct {
	run     int
	call    api.ToolCall
	result  api.ToolResult
	message api.Message
}

// compactDoneMsg reports a manual /compact.
type compactDoneMsg struct {
	run      int
	messages []api.Message
	err      error
}

// liveState is the reply being streamed. The agent goroutine writes it and the
// view reads it.
type liveState struct {
	mu     sync.Mutex
	run    int
	text   strings.Builder
	status string
}

func (l *liveState) reset(run int, status string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.run, l.status = run, status
	l.text.Reset()
}

// update applies f unless the run is over.
func (l *liveState) update(run int, f func()) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.run == run {
		f()
	}
}

func (l *liveState) snapshot() (text, status string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String(), l.status
}

// SendMessage sends a user message to the model.
func (m *SimpleModel) SendMessage(input string) tea.Cmd {
	slog.Info("User sending message", slog.Int("length", len(input)))

	m.addThreadNews(false)
	m.addPrompt(input)
	return m.requestTurn()
}

// beginRun starts a cancellable operation and returns its context and ID.
func (m *SimpleModel) beginRun(status string) (context.Context, int) {
	m.endRun()
	ctx, cancel := context.WithCancel(context.Background())
	m.cancelRun = cancel
	m.loading = true
	m.statusMsg = status
	m.operationStartedAt = time.Now()
	m.live.reset(m.run, status)
	return ctx, m.run
}

// endRun cancels the current operation, if any, and disowns its results.
func (m *SimpleModel) endRun() {
	if m.cancelRun != nil {
		m.cancelRun()
		m.cancelRun = nil
	}
	m.run++
	m.loading = false
	m.operationStartedAt = time.Time{}
	m.live.reset(m.run, "")
}

// cancelCurrentRequest stops the running operation. The conversation is left in
// a state that can be continued.
func (m *SimpleModel) cancelCurrentRequest() {
	if partial, _ := m.live.snapshot(); strings.TrimSpace(partial) != "" {
		m.AddDisplayContent(partial)
	}
	m.endRun()
	m.pendingToolCalls = nil
	m.waitingForApproval = false
	m.messages = api.RepairToolPairs(m.messages)
	m.statusMsg = "Cancelled"
	m.AddDisplayContent(lipgloss.NewStyle().
		Foreground(lipgloss.Color("#FF7F50")).
		Render("✗ Cancelled"), "")
	m.returnQueued()
	m.saveSession()
}

// requestTurn asks the model for its next reply.
func (m *SimpleModel) requestTurn() tea.Cmd {
	ctx, run := m.beginRun("Waiting for model")
	ag, live, messages := m.agent, m.live, m.messages

	request := func() tea.Msg {
		var notices []string
		compacted := false
		next, completion, err := ag.Turn(ctx, messages, agent.Events{
			Text: func(s string) {
				live.update(run, func() {
					live.text.WriteString(s)
					live.status = "Receiving reply"
				})
			},
			TextReset: func() { live.update(run, live.text.Reset) },
			Status:    func(s string) { live.update(run, func() { live.status = s }) },
			Notice:    func(s string) { notices = append(notices, s) },
			Compacted: func() { compacted = true },
		})
		return turnDoneMsg{run: run, messages: next, completion: completion, notices: notices, compacted: compacted, err: err}
	}
	return tea.Batch(request, loadingTick(run))
}

// handleTurnDone shows the reply and continues with the requested tools.
func (m *SimpleModel) handleTurnDone(msg turnDoneMsg) tea.Cmd {
	if msg.run != m.run {
		return nil
	}
	m.endRun()
	if msg.compacted {
		m.keepForUndo()
	}
	m.messages = msg.messages
	for _, n := range msg.notices {
		m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FFA500")).Render("! " + n))
	}
	if msg.err != nil {
		m.showError(msg.err)
		m.returnQueued()
		m.saveSession()
		return nil
	}
	m.saveSession()

	if u := msg.completion.Usage; u != nil {
		m.currentUsage = u
		m.sessionPromptTokens += u.PromptTokens
		m.sessionCompletionTokens += u.CompletionTokens
	}

	reply := msg.completion.Message
	m.showAssistantText(reply.Content)
	for _, tc := range reply.ToolCalls {
		m.showToolCall(tc)
	}

	if len(reply.ToolCalls) > 0 {
		m.pendingToolCalls = reply.ToolCalls
		if m.needsApproval() {
			m.askForApproval()
			return notify("Ashron needs your approval", summarizeToolForApproval(m.pendingApprovalCalls()[0]))
		}
		return m.executeNextTool()
	}

	news := m.addThreadNews(true)
	if m.deliverQueued() || news {
		return m.requestTurn()
	}
	if reminder, ok := m.agent.SubagentReminder(); ok {
		m.messages = append(m.messages, reminder)
		return m.requestTurn()
	}

	if strings.TrimSpace(reply.Content) == "" {
		m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FFA500")).Render("! The model returned an empty reply."))
	}
	m.AddDisplayContent("")
	m.statusMsg = "Ready"
	m.savePlanIfNeeded(reply.Content)
	return notify("Ashron is done", reply.Content)
}

func (m *SimpleModel) showAssistantText(text string) {
	if strings.TrimSpace(text) == "" {
		return
	}
	label := lipgloss.NewStyle().Foreground(lipgloss.Color("#FAFAFA")).Render("Ashron: ")
	lines := strings.Split(strings.Trim(renderMarkdown(text, m.width), "\n"), "\n")
	lines[0] = label + lines[0]
	m.AddDisplayContent(lines...)
}

// showToolCall adds what a tool call is about to do, including the full diff of
// an edit, so that it can be reviewed before it is approved.
func (m *SimpleModel) showToolCall(tc api.ToolCall) {
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("#808080"))
	for _, line := range toolCallSummaryLines(tc) {
		m.AddDisplayContent(dim.Render(sanitizeForDisplay(line)))
	}
	if diff := tools.PreviewEdit(tc); diff != "" {
		m.AddDisplayContent(renderDiff(diff)...)
	}
	if tc.Function.Name == tools.MergeThreadTool {
		preview, err := m.mergePreview(tc)
		if err != nil {
			preview = []string{"    " + err.Error()}
		}
		for _, line := range preview {
			m.AddDisplayContent(dim.Render(sanitizeForDisplay(line)))
		}
	}
}

func renderDiff(diff string) []string {
	var (
		added   = lipgloss.NewStyle().Foreground(lipgloss.Color("#04B575"))
		removed = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF6B6B"))
		same    = lipgloss.NewStyle().Foreground(lipgloss.Color("#808080"))
	)
	lines := strings.Split(diff, "\n")
	for i, line := range lines {
		style := same
		switch {
		case strings.HasPrefix(line, "+"):
			style = added
		case strings.HasPrefix(line, "-"):
			style = removed
		}
		lines[i] = style.Render("    " + sanitizeForDisplay(line))
	}
	return lines
}

// executeNextTool executes the first pending tool call. Tools run one at a time
// so that the display can show which one is running.
func (m *SimpleModel) executeNextTool() tea.Cmd {
	if len(m.pendingToolCalls) == 0 {
		return nil
	}
	tc := m.pendingToolCalls[0]
	m.pendingToolCalls = m.pendingToolCalls[1:]
	if tc.Function.Name == tools.AskUserTool && m.policy.Denied(tc) == "" {
		return m.ask(tc)
	}

	ctx, run := m.beginRun("Executing: " + tc.Function.Name)
	ag := m.agent
	execute := func() tea.Msg {
		result, message := ag.RunTool(ctx, tc)
		return toolDoneMsg{run: run, call: tc, result: result, message: message}
	}
	return tea.Batch(execute, loadingTick(run))
}

// handleToolDone records a tool result, then runs the next tool or returns to
// the model.
func (m *SimpleModel) handleToolDone(msg toolDoneMsg) tea.Cmd {
	if msg.run != m.run {
		return nil
	}
	m.endRun()
	m.messages = append(m.messages, msg.message)
	m.saveSession()
	m.showToolResult(msg.call, msg.result)
	return m.continueTools()
}

// continueTools runs the next tool, or returns to the model after the last one.
func (m *SimpleModel) continueTools() tea.Cmd {
	if len(m.pendingToolCalls) > 0 {
		return m.executeNextTool()
	}
	m.addThreadNews(false)
	m.deliverQueued()
	return m.requestTurn()
}

// showToolResult shows errors and the end of command output. Other results are
// only of interest to the model.
func (m *SimpleModel) showToolResult(tc api.ToolCall, result api.ToolResult) {
	const maxLines = 8
	if result.Error == nil && tc.Function.Name != "execute_command" {
		return
	}
	style := lipgloss.NewStyle().Foreground(lipgloss.Color("#666666"))
	if result.Error != nil {
		style = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF7F50"))
	}
	lines := strings.Split(strings.TrimSpace(result.Output), "\n")
	if len(lines) > maxLines {
		hidden := len(lines) - maxLines
		lines = append([]string{fmt.Sprintf("... %d more lines", hidden)}, lines[hidden:]...)
	}
	for _, line := range lines {
		m.AddDisplayContent(style.Render("    │ " + clipRunes(sanitizeForDisplay(line), 200)))
	}
}

func (m *SimpleModel) showError(err error) {
	m.statusMsg = "Error"
	display := lipgloss.NewStyle().
		Foreground(lipgloss.Color("#FF3333")).
		Bold(true).
		Width(max(m.width-4, 40)).
		Render("✗ Error: " + err.Error())
	m.AddDisplayContent(strings.Split(display, "\n")...)
	m.AddDisplayContent("")
}

// CompactContext starts a manual compaction.
func (m *SimpleModel) CompactContext() tea.Cmd {
	ctx, run := m.beginRun("Compacting context")
	ag, messages := m.agent, m.messages
	compact := func() tea.Msg {
		compacted, err := ag.Compact(ctx, messages)
		return compactDoneMsg{run: run, messages: compacted, err: err}
	}
	return tea.Batch(compact, loadingTick(run))
}

func (m *SimpleModel) handleCompactDone(msg compactDoneMsg) tea.Cmd {
	if msg.run != m.run {
		return nil
	}
	m.endRun()
	if msg.err != nil {
		m.showError(msg.err)
		m.returnQueued()
		return nil
	}
	before := len(m.messages)
	m.keepForUndo()
	m.messages = msg.messages
	m.saveSession()
	m.statusMsg = "Ready"
	m.AddDisplayContent(lipgloss.NewStyle().
		Foreground(lipgloss.Color("#626262")).
		Render(fmt.Sprintf("Context compacted: %d → %d messages", before, len(m.messages))), "")
	if m.deliverQueued() {
		return m.requestTurn()
	}
	return nil
}

// sanitizeForDisplay removes control characters, so that file contents and
// command output cannot send escape sequences to the user's terminal.
func sanitizeForDisplay(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r < 0x20 && r != '\t', r >= 0x7f && r < 0xa0:
			return -1
		}
		return r
	}, strings.ReplaceAll(s, "\t", "    "))
}

// clipRunes shortens s to at most n characters.
func clipRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}

var exploringTools = map[string]bool{
	"read_file": true, "list_directory": true, "find_files": true, "grep_files": true,
	"get_diagnostics": true, "read_skill": true, "fetch_url": true, "web_search": true, "get_tool_result": true,
}

func toolCallSummaryLines(tc api.ToolCall) []string {
	lines := []string{"• Used tool"}
	switch name := tc.Function.Name; {
	case exploringTools[name]:
		lines[0] = "• Explored"
	case agent.IsEditTool(name):
		lines[0] = "• Edited"
	case name == "execute_command":
		lines[0] = "• Ran"
	}

	if tc.Function.Name == "read_file" {
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.Path != "" {
			return append(lines, "  └ Read file: "+args.Path)
		}
		return append(lines, "  └ Read file")
	}
	if agent.IsEditTool(tc.Function.Name) {
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil || args.Path == "" {
			return append(lines, "  └ "+tc.Function.Name)
		}
		return append(lines, "  └ "+args.Path)
	}
	if tc.Function.Name == "execute_command" {
		var args tools.ExecuteCommandArgs
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && strings.TrimSpace(args.Command) != "" {
			if args.Background {
				lines[0] = "• Started in the background"
			}
			return append(lines, "  └ $ "+strings.TrimSpace(args.Command))
		}
		return append(lines, "  └ execute_command")
	}
	if tc.Function.Name == "list_directory" {
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.Path != "" {
			return append(lines, "  └ List directory: "+args.Path)
		}
		return append(lines, "  └ List directory")
	}
	if tc.Function.Name == "find_files" || tc.Function.Name == "grep_files" {
		label := "  └ Find files"
		if tc.Function.Name == "grep_files" {
			label = "  └ Grep"
		}
		var args struct {
			Pattern string `json:"pattern"`
			Path    string `json:"path"`
			Glob    string `json:"glob"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil || args.Pattern == "" {
			return append(lines, label)
		}
		label += ": " + truncateForApproval(args.Pattern)
		if args.Path != "" {
			label += " in " + args.Path
		}
		if args.Glob != "" {
			label += " (" + args.Glob + ")"
		}
		return append(lines, label)
	}
	if tc.Function.Name == "fetch_url" {
		var args struct {
			URL string `json:"url"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.URL != "" {
			return append(lines, "  └ Fetch URL: "+args.URL)
		}
		return append(lines, "  └ Fetch URL")
	}
	if tc.Function.Name == "web_search" {
		var args struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.Query != "" {
			return append(lines, "  └ Search the web: "+truncateForApproval(args.Query))
		}
		return append(lines, "  └ Search the web")
	}
	if tc.Function.Name == tools.AskUserTool {
		lines[0] = "• Question"
		if q, err := tools.ParseQuestion(tc.Function.Arguments); err == nil {
			return append(lines, "  └ "+oneLine(q.Question))
		}
		return lines
	}
	if tc.Function.Name == "get_diagnostics" {
		var args struct {
			Path string `json:"path"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.Path != "" {
			return append(lines, "  └ Diagnostics: "+args.Path)
		}
		return append(lines, "  └ Diagnostics")
	}
	if tc.Function.Name == "read_skill" {
		var args struct {
			Name string `json:"name"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.Name != "" {
			return append(lines, "  └ Read skill: "+args.Name)
		}
		return append(lines, "  └ Read skill")
	}
	if tc.Function.Name == "get_tool_result" {
		var args struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.ID != "" {
			return append(lines, "  └ Get tool result: "+args.ID)
		}
		return append(lines, "  └ Get tool result")
	}
	if tc.Function.Name == "update_todos" {
		todos, err := tools.ParseTodos(tc.Function.Arguments)
		if err != nil {
			return append(lines, "  └ Update todos")
		}
		lines[0] = "• Todos"
		for _, t := range todos {
			lines = append(lines, "    "+truncateForApproval(tools.FormatTodo(t)))
		}
		return lines
	}
	if tc.Function.Name == "command_output" || tc.Function.Name == "stop_command" {
		label := "  └ Read background command"
		if tc.Function.Name == "stop_command" {
			label = "  └ Stop background command"
		}
		var args struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.ID != "" {
			label += ": " + args.ID
		}
		return append(lines, label)
	}
	if tc.Function.Name == "spawn_subagent" {
		var args tools.SpawnSubagentArgs
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.Prompt != "" {
			label := "  └ Spawn subagent"
			if args.Agent != "" {
				label += " (" + args.Agent + ")"
			}
			return append(lines, label+": "+truncateForApproval(args.Prompt))
		}
		return append(lines, "  └ Spawn subagent")
	}
	if tc.Function.Name == "send_subagent_input" {
		var args struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.ID != "" {
			return append(lines, "  └ Send subagent input: "+args.ID)
		}
		return append(lines, "  └ Send subagent input")
	}
	if tc.Function.Name == "wait_subagent" {
		var args tools.WaitSubagentArgs
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil {
			ids := args.IDs
			if args.ID != "" {
				ids = append([]string{args.ID}, ids...)
			}
			return append(lines, "  └ Wait subagent: "+strings.Join(ids, ", "))
		}
		return append(lines, "  └ Wait subagent")
	}
	if tc.Function.Name == "close_subagent" {
		var args struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.ID != "" {
			return append(lines, "  └ Close subagent: "+args.ID)
		}
		return append(lines, "  └ Close subagent")
	}
	if tc.Function.Name == "get_subagent_log" {
		var args struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.ID != "" {
			return append(lines, "  └ Get subagent log: "+args.ID)
		}
		return append(lines, "  └ Get subagent log")
	}
	if tc.Function.Name == "list_subagents" {
		return append(lines, "  └ List subagents")
	}
	if tools.IsThreadTool(tc.Function.Name) {
		lines[0] = "• Threads"
		if tc.Function.Name == "start_thread" {
			var args tools.StartThreadArgs
			if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err != nil {
				return append(lines, "  └ Start thread")
			}
			return append(lines, "  └ Start thread: "+oneLine(args.Title), "    "+truncateForApproval(oneLine(args.Prompt)))
		}
		label := "  └ " + strings.ToUpper(tc.Function.Name[:1]) + strings.ReplaceAll(tc.Function.Name[1:], "_", " ")
		args, err := tools.ParseThreadArgs(tc.Function.Arguments)
		if err != nil || args.ID == "" {
			return append(lines, label)
		}
		label += ": " + args.ID
		if args.Message != "" {
			return append(lines, label, "    "+truncateForApproval(oneLine(args.Message)))
		}
		return append(lines, label)
	}
	if tc.Function.Name == "memory_write" {
		var args struct {
			Scope string `json:"scope"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.Scope != "" {
			return append(lines, "  └ Memory write ("+args.Scope+")")
		}
		return append(lines, "  └ Memory write")
	}
	if tc.Function.Name == "memory_list" {
		return append(lines, "  └ Memory list")
	}
	if tc.Function.Name == "scratchpad_write" {
		var args struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.Key != "" {
			return append(lines, "  └ Scratchpad write: "+args.Key)
		}
		return append(lines, "  └ Scratchpad write")
	}
	if tc.Function.Name == "scratchpad_read" {
		var args struct {
			Key string `json:"key"`
		}
		if err := json.Unmarshal([]byte(tc.Function.Arguments), &args); err == nil && args.Key != "" {
			return append(lines, "  └ Scratchpad read: "+args.Key)
		}
		return append(lines, "  └ Scratchpad read")
	}

	line := "  └ " + tc.Function.Name
	if args := strings.TrimSpace(tc.Function.Arguments); args != "" && args != "{}" {
		line += " " + truncateForApproval(args)
	}
	return append(lines, line)
}

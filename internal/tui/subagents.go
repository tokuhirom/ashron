package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tokuhirom/ashron/internal/agent"
	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/subagent"
)

// subagentApprovalMsg is a tool call of a subagent that waits for the user.
type subagentApprovalMsg struct {
	ctx context.Context // of the subagent
	id  string
	// policy is the one the call is subject to.
	policy *agent.Policy
	call   api.ToolCall
	reply  chan bool // buffered, so that answering never blocks
}

// approveForSubagent asks the user. It runs on the goroutine of the subagent.
func (m *SimpleModel) approveForSubagent(ctx context.Context, id string, policy *agent.Policy, tc api.ToolCall) (bool, error) {
	req := subagentApprovalMsg{ctx: ctx, id: id, policy: policy, call: tc, reply: make(chan bool, 1)}
	select {
	case m.subagentRequests <- req:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	select {
	case ok := <-req.reply:
		return ok, nil
	case <-ctx.Done():
		return false, ctx.Err()
	}
}

// nextSubagentRequest waits for the next request.
func (m *SimpleModel) nextSubagentRequest() tea.Cmd {
	return func() tea.Msg { return <-m.subagentRequests }
}

func (m *SimpleModel) addSubagentApproval(req subagentApprovalMsg) {
	if !needsApproval(req.policy, req.call) { // allowed in the meantime
		req.reply <- true
		return
	}
	m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FFA500")).Render(req.id + " wants to:"))
	m.showToolCall(req.call)
	m.subagentApprovals = append(m.subagentApprovals, req)
}

// dropStaleSubagentApprovals forgets requests of subagents that have ended.
func (m *SimpleModel) dropStaleSubagentApprovals() {
	m.subagentApprovals = slices.DeleteFunc(m.subagentApprovals, func(r subagentApprovalMsg) bool { return r.ctx.Err() != nil })
}

// handleSubagentApprovalKey answers the oldest request. The keys are Ctrl
// combinations because a request can appear while the user is typing.
func (m *SimpleModel) handleSubagentApprovalKey(key rune) bool {
	m.dropStaleSubagentApprovals()
	if len(m.subagentApprovals) == 0 || m.waitingForApproval {
		return false
	}
	req := m.subagentApprovals[0]
	verdict, color := "✓ Approved for ", "#04B575"
	switch key {
	case 'y':
	case 's':
		m.allowForSession(req.policy, req.call)
	case 'r':
		verdict, color = "✗ Rejected for ", "#FF3333"
	default:
		return false
	}
	req.reply <- key != 'r'
	m.subagentApprovals = m.subagentApprovals[1:]
	m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color(color)).
		Render(verdict + req.id + ": " + summarizeToolForApproval(req.call)))

	if key == 's' { // the grant may cover others as well
		m.subagentApprovals = slices.DeleteFunc(m.subagentApprovals, func(r subagentApprovalMsg) bool {
			if needsApproval(r.policy, r.call) {
				return false
			}
			r.reply <- true
			return true
		})
	}
	return true
}

// renderSubagents shows what the subagents are doing and the oldest request.
func (m *SimpleModel) renderSubagents() string {
	var b strings.Builder
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("#666666"))
	for _, s := range m.subagentSummary {
		label := lipgloss.NewStyle().Foreground(lipgloss.Color("#888888")).Render(fmt.Sprintf("  🤖 %s (%s): ", s.ID, s.Agent))
		line := s.LastLine
		if line == "" {
			line = "(starting...)"
		}
		b.WriteString(label + dim.Render(clipRunes(sanitizeForDisplay(line), m.width-lipgloss.Width(label)-2)) + "\n")
	}
	if len(m.subagentApprovals) == 0 || m.waitingForApproval {
		return b.String()
	}

	req := m.subagentApprovals[0]
	title := req.id + " asks: " + summarizeToolForApproval(req.call)
	if n := len(m.subagentApprovals); n > 1 {
		title += fmt.Sprintf("  (1 of %d)", n)
	}
	if danger, reason := approvalDanger(&m.config.Tools, req.call); danger {
		title = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF3333")).Bold(true).Render("[DANGER] "+title) + "\n" + reason
	}
	if access, outside, err := req.policy.ExternalAccess(req.call); err == nil && outside {
		title += fmt.Sprintf("\nexternal fs access: %s %s", access.Kind, access.Path)
	}
	b.WriteString(lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("#FFA500")).
		Padding(0, 1).
		Render(title+"\n"+approvalWhy(&m.config.Tools, req.call)+"\n[Ctrl+Y] Approve once   [Ctrl+S] Allow for session   [Ctrl+R] Reject") + "\n")
	return b.String()
}

// showAgents lists the kinds of subagents and those of this session.
func (m *SimpleModel) showAgents() {
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("#626262"))
	m.AddDisplayContent(dim.Render("Agents:"))
	for _, d := range subagent.Discover() {
		var notes []string
		if d.Edit {
			notes = append(notes, "can edit")
		}
		if d.Model != "" {
			notes = append(notes, "model "+d.Model)
		}
		if d.Source != "" {
			notes = append(notes, d.Source)
		}
		line := "  " + d.Name + ": " + d.Description
		if len(notes) > 0 {
			line += " (" + strings.Join(notes, ", ") + ")"
		}
		m.AddDisplayContent(sanitizeForDisplay(line))
	}
	if running := m.agent.Subagents.List(); len(running) > 0 {
		m.AddDisplayContent(dim.Render("Subagents of this session:"))
		for _, s := range running {
			m.AddDisplayContent(fmt.Sprintf("  %s (%s) %s", s.ID, s.Agent, s.Status))
		}
	}
	m.AddDisplayContent(dim.Render("Define your own in .ashron/agents/<name>.md or $XDG_CONFIG_HOME/ashron/agents/<name>.md."), "")
}

// allowForSession remembers the approval of one call and says what it covers.
func (m *SimpleModel) allowForSession(policy *agent.Policy, tc api.ToolCall) {
	style := lipgloss.NewStyle().Foreground(lipgloss.Color("#04B575"))
	if grant := policy.AllowForSession(tc); grant != "" {
		m.AddDisplayContent(style.Render("✓ Allowed for this session: " + sanitizeForDisplay(grant)))
	} else if agent.IsEditTool(tc.Function.Name) && policy.Mode() == agent.ModeDefault {
		policy.SetMode(agent.ModeAutoEdit)
		m.AddDisplayContent(style.Render("✓ Edits in the workspace are now accepted (Shift+Tab to change)"))
	}
}

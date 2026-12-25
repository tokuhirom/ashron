package tui

import (
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tokuhirom/ashron/internal/mcp"
)

type mcpStatusMsg struct {
	servers []mcp.Status
}

// RenderMCP shows the MCP servers, after reconnecting them if asked to.
func (m *SimpleModel) RenderMCP(args []string) tea.Cmd {
	if len(args) > 0 && args[0] == "reconnect" {
		m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#626262")).Render("Reconnecting MCP servers..."))
		return func() tea.Msg {
			m.mcp.Reconnect()
			return mcpStatusMsg{m.mcp.Status()}
		}
	}
	m.showMCPStatus(m.mcp.Status())
	return nil
}

func (m *SimpleModel) showMCPStatus(servers []mcp.Status) {
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("#626262"))
	if len(servers) == 0 {
		m.AddDisplayContent(dim.Render("No MCP servers configured. Add them under mcp_servers in ashron.yaml."), "")
		return
	}
	colors := map[string]string{"connected": "#04B575", "connecting": "#FFA500", "failed": "#FF3333"}
	m.AddDisplayContent(dim.Render("MCP servers:"))
	for _, s := range servers {
		state := s.State
		if s.State == "connected" {
			state = fmt.Sprintf("connected, %d tools", len(s.Tools))
		}
		m.AddDisplayContent("  " + s.Name + " " + lipgloss.NewStyle().Foreground(lipgloss.Color(colors[s.State])).Render(state))
		for _, line := range strings.Split(sanitizeForDisplay(s.Error), "\n") {
			if line != "" {
				m.AddDisplayContent(dim.Render("    " + line))
			}
		}
		for _, name := range s.Tools {
			m.AddDisplayContent(dim.Render("    " + name))
		}
	}
	m.AddDisplayContent("")
}

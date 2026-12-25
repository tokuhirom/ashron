package tui

import (
	"context"
	"fmt"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tokuhirom/ashron/internal/mcp"
)

type mcpStatusMsg struct {
	servers []mcp.Status
}

// mcpLoginMsg asks the user to open url in a browser. The login goes on until
// done delivers its result.
type mcpLoginMsg struct {
	server string
	url    string
	done   <-chan error
}

type mcpLoginDoneMsg struct {
	server  string
	err     error
	servers []mcp.Status
}

// mcpLoginNeededMsg reports the servers that cannot be used without a login.
type mcpLoginNeededMsg struct {
	servers []string
}

// RenderMCP shows the MCP servers, or reconnects or logs in to them.
func (m *SimpleModel) RenderMCP(args []string) tea.Cmd {
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("#626262"))
	manager := m.mcp
	switch {
	case len(args) == 0:
		m.showMCPStatus(manager.Status())
		return nil
	case len(args) == 1 && args[0] == "reconnect":
		m.AddDisplayContent(dim.Render("Reconnecting MCP servers..."))
		return func() tea.Msg {
			manager.Reconnect()
			return mcpStatusMsg{manager.Status()}
		}
	case len(args) == 2 && args[0] == "login":
		m.AddDisplayContent(dim.Render("Logging in to " + sanitizeForDisplay(args[1]) + "..."))
		return loginMCP(manager, args[1])
	case len(args) == 2 && args[0] == "logout":
		return func() tea.Msg {
			if err := manager.Logout(context.Background(), args[1]); err != nil {
				return mcpLoginDoneMsg{server: args[1], err: err}
			}
			return mcpStatusMsg{manager.Status()}
		}
	}
	m.AddDisplayContent(lipgloss.NewStyle().
		Foreground(lipgloss.Color("#FF3333")).
		Render("Usage: /mcp [reconnect|login <server>|logout <server>]"), "")
	return nil
}

func loginMCP(manager *mcp.Manager, server string) tea.Cmd {
	return func() tea.Msg {
		urls := make(chan string, 1)
		done := make(chan error, 1)
		go func() {
			done <- manager.Login(context.Background(), server, func(url string) {
				urls <- url
				mcp.OpenBrowser(url)
			})
		}()
		select {
		case url := <-urls:
			return mcpLoginMsg{server: server, url: url, done: done}
		case err := <-done:
			return mcpLoginDoneMsg{server: server, err: err, servers: manager.Status()}
		}
	}
}

func (m *SimpleModel) showMCPLogin(msg mcpLoginMsg) tea.Cmd {
	m.AddDisplayContent("Log in to " + sanitizeForDisplay(msg.server) + " in your browser. If it did not open, go to:")
	// The viewport cuts long lines. The link keeps every part clickable.
	link := lipgloss.NewStyle().Foreground(lipgloss.Color("#7D9FFF")).Hyperlink(msg.url, "id=mcp-login")
	for rest := []rune(sanitizeForDisplay(msg.url)); len(rest) > 0; {
		n := min(len(rest), max(m.width-2, 20))
		m.AddDisplayContent(link.Render(string(rest[:n])))
		rest = rest[n:]
	}
	m.AddDisplayContent("")
	manager := m.mcp
	return func() tea.Msg {
		err := <-msg.done
		return mcpLoginDoneMsg{server: msg.server, err: err, servers: manager.Status()}
	}
}

func (m *SimpleModel) showMCPLoginDone(msg mcpLoginDoneMsg) {
	if msg.err != nil {
		m.AddDisplayContent(lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FF3333")).
			Width(max(m.width-2, 20)).
			Render(sanitizeForDisplay(fmt.Sprintf("MCP server %s: %v", msg.server, msg.err))), "")
		return
	}
	for _, s := range msg.servers {
		if s.Name == msg.server {
			m.AddDisplayContent(lipgloss.NewStyle().
				Foreground(lipgloss.Color("#04B575")).
				Render(sanitizeForDisplay(fmt.Sprintf("✓ Logged in to %s, %d tools", s.Name, len(s.Tools)))), "")
		}
	}
}

// checkMCPLogins waits for the servers and looks for those that need a login.
func checkMCPLogins(manager *mcp.Manager) tea.Cmd {
	return func() tea.Msg {
		manager.Tools(context.Background())
		var msg mcpLoginNeededMsg
		for _, s := range manager.Status() {
			if s.State == mcp.StateNeedsLogin {
				msg.servers = append(msg.servers, s.Name)
			}
		}
		if len(msg.servers) == 0 {
			return nil
		}
		return msg
	}
}

func (m *SimpleModel) showMCPLoginNeeded(servers []string) {
	for _, name := range servers {
		m.AddDisplayContent(lipgloss.NewStyle().
			Foreground(lipgloss.Color("#FFA500")).
			Render(sanitizeForDisplay(fmt.Sprintf("MCP server %s needs a login. Use /mcp login %s", name, name))))
	}
}

func (m *SimpleModel) showMCPStatus(servers []mcp.Status) {
	dim := lipgloss.NewStyle().Foreground(lipgloss.Color("#626262"))
	if len(servers) == 0 {
		m.AddDisplayContent(dim.Render("No MCP servers configured. Add them under mcp_servers in ashron.yaml."), "")
		return
	}
	colors := map[string]string{
		mcp.StateConnected:  "#04B575",
		mcp.StateConnecting: "#FFA500",
		mcp.StateNeedsLogin: "#FFA500",
		mcp.StateFailed:     "#FF3333",
	}
	m.AddDisplayContent(dim.Render("MCP servers:"))
	for _, s := range servers {
		state := s.State
		if s.State == mcp.StateConnected {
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

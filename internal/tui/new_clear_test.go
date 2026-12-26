package tui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/session"
)

func TestStartNewSessionResetsConversationAndSessionID(t *testing.T) {
	server := newDummyChatServer(t, func(_ int, _ api.ChatCompletionRequest) []api.StreamResponse { return nil })
	defer server.Close()

	m := newE2EModel(t, server.URL)
	oldID := m.sess.ID
	m.addUserMessage("keep in old session")

	_ = m.StartNewSession()

	if m.sess == nil || m.sess.ID == "" {
		t.Fatalf("new session should be set")
	}
	if m.sess.ID == oldID {
		t.Fatalf("session id should change on /new")
	}
	if len(m.messages) == 0 || m.messages[0].Role != "system" {
		t.Fatalf("new session should start with system prompt")
	}
	for _, msg := range m.messages {
		if msg.Role == "user" && strings.Contains(msg.Content, "keep in old session") {
			t.Fatalf("old conversation should not remain in new session")
		}
	}

	oldSess, err := session.Load(oldID)
	if err != nil {
		t.Fatalf("old session must remain loadable: %v", err)
	}
	if got := oldSess.Messages[len(oldSess.Messages)-1].Content; got != "keep in old session" {
		t.Fatalf("old session latest message = %q", got)
	}
}

func TestClearCommandResetsDisplayHeader(t *testing.T) {
	server := newDummyChatServer(t, func(_ int, _ api.ChatCompletionRequest) []api.StreamResponse { return nil })
	defer server.Close()

	m := newE2EModel(t, server.URL)
	m.AddDisplayContent("temp line")

	cmd, ok := m.commandRegistry.GetCommand("/clear")
	if !ok {
		t.Fatalf("/clear command not found")
	}
	_ = cmd.Body(m.commandRegistry, m, nil)

	joined := strings.Join(m.displayContent, "\n")
	if !strings.Contains(joined, "Ashron - AI Coding Assistant") {
		t.Fatalf("header missing after /clear")
	}
	if strings.Contains(joined, "temp line") {
		t.Fatalf("/clear should remove previous display content")
	}
}

func TestCtrlLClearsTheScreenButKeepsTheConversation(t *testing.T) {
	server := newDummyChatServer(t, func(_ int, _ api.ChatCompletionRequest) []api.StreamResponse { return nil })
	defer server.Close()

	m := newE2EModel(t, server.URL)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	screen := func() string {
		m.View()
		return m.viewport.View()
	}
	m.addUserMessage("first question")
	for range 50 {
		m.AddDisplayContent("old line")
	}
	messages := len(m.messages)

	ctrl(m, 'l')
	if got := strings.TrimSpace(screen()); got != "" {
		t.Fatalf("the screen should be empty, got %q", got)
	}
	if len(m.messages) != messages {
		t.Fatalf("the conversation has %d messages, want %d", len(m.messages), messages)
	}

	// New output starts at the top, also after the size has changed.
	m.AddDisplayContent("new line")
	for _, height := range []int{30, 40, 20} {
		m.Update(tea.WindowSizeMsg{Width: 80, Height: height})
		got := screen()
		if first, _, _ := strings.Cut(got, "\n"); strings.TrimSpace(first) != "new line" || strings.Contains(got, "old line") {
			t.Fatalf("height %d: new output should start at the top, got %q", height, got)
		}
	}

	m.Update(tea.KeyPressMsg{Code: tea.KeyPgUp})
	if got := screen(); !strings.Contains(got, "old line") {
		t.Fatalf("scrolling up should show the old output, got %q", got)
	}

	// Once the screen is full, the newest output is shown as usual.
	for range 50 {
		m.AddDisplayContent("more")
	}
	m.AddDisplayContent("last line")
	if got := strings.TrimSpace(screen()); !strings.HasSuffix(got, "last line") {
		t.Fatalf("the newest output should be visible, got %q", got)
	}
}

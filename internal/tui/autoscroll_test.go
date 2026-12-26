package tui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tokuhirom/ashron/internal/api"
)

// newFullScreenModel returns a model whose conversation is longer than the screen.
func newFullScreenModel(t *testing.T) *SimpleModel {
	t.Helper()
	server := newDummyChatServer(t, func(_ int, _ api.ChatCompletionRequest) []api.StreamResponse { return nil })
	t.Cleanup(server.Close)

	m := newE2EModel(t, server.URL)
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	for i := range 60 {
		m.AddDisplayContent(fmt.Sprintf("old line %d", i))
	}
	m.View()
	return m
}

func stream(m *SimpleModel, text string) {
	m.live.update(m.run, func() { m.live.text.WriteString(text) })
	m.View()
}

func assertVisible(t *testing.T, m *SimpleModel, want string) {
	t.Helper()
	m.View()
	if got := m.viewport.View(); !strings.Contains(got, want) {
		t.Fatalf("%q should be visible, got %q", want, got)
	}
}

func TestStreamedReplyIsFollowed(t *testing.T) {
	m := newFullScreenModel(t)
	m.SendMessage("question")
	for i := range 40 {
		stream(m, fmt.Sprintf("token %d\n", i))
		assertVisible(t, m, fmt.Sprintf("token %d", i))
	}
}

func TestLastLineStaysVisibleWhenTheViewportShrinks(t *testing.T) {
	t.Run("command output", func(t *testing.T) {
		m := newFullScreenModel(t)
		m.loading = true
		m.cmdOutputLines = []string{"a", "b", "c"}
		assertVisible(t, m, "old line 59")
	})
	t.Run("approval panel", func(t *testing.T) {
		m := newFullScreenModel(t)
		m.pendingToolCalls = []api.ToolCall{{
			ID: "1", Type: "function",
			Function: api.FunctionCall{Name: "execute_command", Arguments: `{"command":"rm -rf x"}`},
		}}
		m.askForApproval()
		assertVisible(t, m, "old line 59")
	})
	t.Run("terminal", func(t *testing.T) {
		m := newFullScreenModel(t)
		m.Update(tea.WindowSizeMsg{Width: 80, Height: 20})
		assertVisible(t, m, "old line 59")
	})
}

func TestStreamingDoesNotMoveAScrolledUpViewport(t *testing.T) {
	m := newFullScreenModel(t)
	m.viewport.PageUp()
	offset := m.viewport.YOffset()

	m.loading = true
	for range 40 {
		stream(m, "token\n")
	}
	if got := m.viewport.YOffset(); got != offset {
		t.Fatalf("the scroll position moved from %d to %d", offset, got)
	}
}

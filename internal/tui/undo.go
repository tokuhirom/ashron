package tui

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/session"
	"github.com/tokuhirom/ashron/internal/snapshot"
	"github.com/tokuhirom/ashron/internal/tools"
)

// turn is a prompt that can be undone.
type turn struct {
	session.Turn
	// before is the conversation before the prompt. It is only set when a
	// compaction has replaced that part of the conversation since.
	before []api.Message
}

// undoneTurn is what /redo needs.
type undoneTurn struct {
	turn     turn
	messages []api.Message
	files    snapshot.Restored
}

// restoreDoneMsg reports that the files for /undo or /redo were restored.
type restoreDoneMsg struct {
	redo  bool
	steps []snapshot.Step
	files snapshot.Restored
	err   error
}

// startTurn has to be called right before a prompt is added to the conversation.
func (m *SimpleModel) startTurn(prompt string) {
	m.collectSteps()
	m.undone = nil
	m.turns = append(m.turns, turn{Turn: session.Turn{Prompt: prompt, Messages: len(m.messages)}})
}

// collectSteps assigns the recorded file changes to the current turn.
func (m *SimpleModel) collectSteps() {
	steps := m.agent.Snapshots.Take()
	if n := len(m.turns); n > 0 {
		m.turns[n-1].Steps = append(m.turns[n-1].Steps, steps...)
	}
}

// keepForUndo saves the conversation before a compaction replaces it.
func (m *SimpleModel) keepForUndo() {
	for i := range m.turns {
		if t := &m.turns[i]; t.before == nil {
			t.before = m.messages[:t.Messages:t.Messages]
		}
	}
}

// storedTurns returns the turns that can be undone after a restart. The
// conversation before a compaction is not stored.
func (m *SimpleModel) storedTurns() []session.Turn {
	var out []session.Turn
	for _, t := range m.turns {
		if t.before == nil {
			out = append(out, t.Turn)
		}
	}
	return out
}

// loadTurns takes over the turns of a resumed session.
func (m *SimpleModel) loadTurns(stored []session.Turn) {
	m.turns, m.undone = nil, nil
	for _, t := range stored {
		if t.Messages >= len(m.messages) || m.messages[t.Messages].Role != "user" || m.messages[t.Messages].Content != t.Prompt {
			m.turns = nil // the conversation was changed in some other way
			continue
		}
		m.turns = append(m.turns, turn{Turn: t})
	}
}

// Undo takes back the last prompt with everything the agent did because of it.
func (m *SimpleModel) Undo() tea.Cmd {
	if len(m.turns) == 0 {
		m.showHint("There is nothing to undo.")
		return nil
	}
	tools.CancelAllRunningSubagents()
	rec, steps := m.agent.Snapshots, m.turns[len(m.turns)-1].Steps
	return m.restoreFiles("Undoing", func() tea.Msg {
		rec.Wait() // for a tool that was just cancelled
		steps := append(slices.Clone(steps), rec.Take()...)
		files, err := rec.Revert(steps)
		return restoreDoneMsg{steps: steps, files: files, err: err}
	})
}

// Redo takes back the last Undo.
func (m *SimpleModel) Redo() tea.Cmd {
	if len(m.undone) == 0 {
		m.showHint("There is nothing to redo.")
		return nil
	}
	rec, files := m.agent.Snapshots, m.undone[len(m.undone)-1].files
	return m.restoreFiles("Redoing", func() tea.Msg {
		files, err := rec.Unrevert(files)
		return restoreDoneMsg{redo: true, files: files, err: err}
	})
}

// restoreFiles runs restore, which cannot be cancelled: the files and the
// conversation must not get out of step.
func (m *SimpleModel) restoreFiles(status string, restore tea.Cmd) tea.Cmd {
	_, run := m.beginRun(status)
	m.restoring = true
	return tea.Batch(restore, loadingTick(run))
}

func (m *SimpleModel) handleRestoreDone(msg restoreDoneMsg) {
	m.restoring = false
	m.endRun()
	if msg.err != nil {
		if !msg.redo {
			m.turns[len(m.turns)-1].Steps = msg.steps
		}
		m.showError(fmt.Errorf("restore files: %w", msg.err))
		return
	}

	verb := "↶ Undone: "
	if msg.redo {
		verb = "↷ Redone: "
		last := m.undone[len(m.undone)-1]
		m.undone = m.undone[:len(m.undone)-1]
		m.turns = append(m.turns, last.turn)
		m.messages = withoutResponseItems(last.messages)
		if m.textarea.Value() == last.turn.Prompt {
			m.textarea.SetValue("")
		}
		m.showHint(verb + clipRunes(oneLine(last.turn.Prompt), 80))
	} else {
		last := m.turns[len(m.turns)-1]
		last.Steps = msg.steps
		m.turns = m.turns[:len(m.turns)-1]
		m.undone = append(m.undone, undoneTurn{turn: last, messages: m.messages, files: msg.files})
		if last.before != nil {
			m.messages = withoutResponseItems(last.before)
		} else {
			m.messages = m.messages[:last.Messages:last.Messages]
		}
		m.textarea.SetValue(last.Prompt)
		m.textarea.CursorEnd()
		m.showHint(verb + clipRunes(oneLine(last.Prompt), 80))
	}
	m.announcedMode = lastAnnouncedMode(m.messages)

	for _, p := range msg.files.Paths {
		m.showHint("  restored " + p)
	}
	for _, p := range msg.files.Skipped {
		m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#FFA500")).
			Render("  ! left alone, because its current content could not be brought back: " + sanitizeForDisplay(p)))
	}
	if !msg.redo {
		m.showHint("Edit the prompt and send it again, or use /redo.")
	}
	m.AddDisplayContent("")
	m.statusMsg = "Ready"
	m.saveSession()
}

// withoutResponseItems drops the encrypted reasoning, which only the model that
// produced it can read. The model may have been switched since.
func withoutResponseItems(messages []api.Message) []api.Message {
	out := slices.Clone(messages)
	for i := range out {
		out[i].ResponseItems = nil
	}
	return out
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func (m *SimpleModel) showHint(text string) {
	m.AddDisplayContent(lipgloss.NewStyle().Foreground(lipgloss.Color("#626262")).Render(sanitizeForDisplay(text)))
}

var errBusy = errors.New("wait until the current operation has finished, or cancel it with Esc")

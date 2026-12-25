package tui

import (
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/subagent"
)

func ctrl(m *SimpleModel, key rune) { m.Update(tea.KeyPressMsg{Code: key, Mod: tea.ModCtrl}) }

// nextRequest delivers the next approval request of a subagent to the model.
func nextRequest(t *testing.T, m *SimpleModel) {
	t.Helper()
	select {
	case req := <-m.subagentRequests:
		m.Update(req)
	case <-time.After(5 * time.Second):
		t.Fatal("no request arrived")
	}
}

func TestSubagentApproval(t *testing.T) {
	t.Chdir(t.TempDir())
	m, _ := newLoopModel(t,
		toolCalls(
			tool("c1", "write_file", `{"path":"yes","content":"x"}`),
			tool("c2", "write_file", `{"path":"no","content":"x"}`),
			tool("c3", "write_file", `{"path":"session1","content":"x"}`),
			tool("c4", "write_file", `{"path":"session2","content":"x"}`)),
		api.Message{Content: "done"})
	m.width, m.height = 100, 40
	worker, err := subagent.Find("worker")
	if err != nil {
		t.Fatal(err)
	}
	id, err := m.agent.Subagents.Spawn(worker, "write files")
	if err != nil {
		t.Fatal(err)
	}

	nextRequest(t, m)
	if view := m.renderFooter(); !strings.Contains(view, "write_file: yes") || !strings.Contains(view, "Ctrl+Y") {
		t.Errorf("the request is not shown:\n%s", view)
	}
	press(m, "y") // ordinary typing must not approve anything
	if len(m.subagentApprovals) != 1 || m.textarea.Value() != "y" {
		t.Fatalf("typing answered the request: %+v", m.subagentApprovals)
	}
	ctrl(m, 'y')
	nextRequest(t, m)
	ctrl(m, 'r')
	nextRequest(t, m)
	ctrl(m, 's') // also covers the last edit

	snap, _, err := m.agent.Subagents.Wait(id, 5*time.Second)
	if err != nil || snap.LastOutput != "done" {
		t.Fatalf("snapshot %+v, err %v", snap, err)
	}
	for name, want := range map[string]bool{"yes": true, "no": false, "session1": true, "session2": true} {
		if _, err := os.Stat(name); (err == nil) != want {
			t.Errorf("%s: written = %v, want %v", name, err == nil, want)
		}
	}
}

func TestSubagentApprovalOfCancelledSubagentDisappears(t *testing.T) {
	t.Chdir(t.TempDir())
	m, _ := newLoopModel(t, toolCalls(tool("c1", "write_file", `{"path":"x","content":"x"}`)))
	worker, _ := subagent.Find("worker")
	if _, err := m.agent.Subagents.Spawn(worker, "write"); err != nil {
		t.Fatal(err)
	}
	nextRequest(t, m)
	m.agent.Subagents.CancelRunning()
	m.Update(subagentTickMsg(time.Now()))
	if len(m.subagentApprovals) != 0 {
		t.Error("the request is still there")
	}
}

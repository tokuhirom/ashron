package tui

import (
	"bytes"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/tokuhirom/ashron/internal/agent"
	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/customcmd"
	"github.com/tokuhirom/ashron/internal/session"
)

func gitDir(t *testing.T) {
	t.Helper()
	t.Chdir(t.TempDir())
	if out, err := exec.Command("git", "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
}

func run(t *testing.T, m *SimpleModel, cmd tea.Cmd) {
	t.Helper()
	if err := runCommandLoop(m, cmd, 40); err != nil {
		t.Fatal(err)
	}
}

func fileContent(name string) string {
	b, err := os.ReadFile(name)
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func writeCall(id, content string) api.Message {
	return toolCalls(tool(id, "write_file", `{"path":"a.txt","content":"`+content+`"}`))
}

func TestUndoRedo(t *testing.T) {
	gitDir(t)
	m, requests := newLoopModel(t,
		writeCall("c1", "one"), api.Message{Content: "first done"},
		writeCall("c2", "two"), api.Message{Content: "second done"},
		api.Message{Content: "third done"})
	m.policy.SetMode(agent.ModeAutoEdit)
	run(t, m, m.submit("first"))
	run(t, m, m.submit("second"))
	if got := fileContent("a.txt"); got != "two" {
		t.Fatalf("a.txt = %q", got)
	}

	run(t, m, m.submit("/undo"))
	if got := fileContent("a.txt"); got != "one" || m.textarea.Value() != "second" {
		t.Errorf("after undo: a.txt = %q, input = %q", got, m.textarea.Value())
	}
	run(t, m, m.submit("/undo"))
	if got := fileContent("a.txt"); got != "<missing>" || len(m.messages) != 1 {
		t.Errorf("after two undos: a.txt = %q, %d messages", got, len(m.messages))
	}
	run(t, m, m.submit("/redo"))
	run(t, m, m.submit("/redo"))
	if got := fileContent("a.txt"); got != "two" || m.messages[len(m.messages)-1].Content != "second done" {
		t.Errorf("after redo: a.txt = %q, last message = %+v", got, m.messages[len(m.messages)-1])
	}

	run(t, m, m.submit("/undo"))
	run(t, m, m.submit("third"))
	for _, msg := range (*requests)[4].Messages {
		if msg.Content == "second" || msg.Content == "second done" {
			t.Errorf("the undone turn was sent: %+v", msg)
		}
	}
	if len(m.undone) != 0 {
		t.Error("a new prompt must drop what could be redone")
	}
}

func TestUndoAfterResume(t *testing.T) {
	gitDir(t)
	m, _ := newLoopModel(t, writeCall("c1", "one"), api.Message{Content: "done"})
	m.policy.SetMode(agent.ModeAutoEdit)
	run(t, m, m.submit("first"))
	stored, err := session.Load(m.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	m.agent.Snapshots.Close()

	m2, err := NewSimpleModel(m.config, stored)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m2.Close)
	run(t, m2, m2.submit("/undo"))
	if got := fileContent("a.txt"); got != "<missing>" || len(m2.messages) != 1 {
		t.Errorf("a.txt = %q, %d messages", got, len(m2.messages))
	}
}

func TestUndoAcrossCompaction(t *testing.T) {
	gitDir(t)
	m, _ := newLoopModel(t, api.Message{Content: "one"}, api.Message{Content: "two"}, api.Message{Content: "SUMMARY"})
	run(t, m, m.submit("first"))
	run(t, m, m.submit("second"))
	run(t, m, m.submit("/compact"))
	if len(m.sess.Turns) != 0 {
		t.Error("turns before a compaction cannot be stored")
	}
	run(t, m, m.submit("/undo"))
	if last := m.messages[len(m.messages)-1]; last.Content != "one" || len(m.messages) != 3 {
		t.Errorf("messages = %+v", m.messages)
	}
}

func TestPromptWhileWorkingIsDeliveredWithTheNextStep(t *testing.T) {
	gitDir(t)
	m, requests := newLoopModel(t, writeCall("c1", "one"), api.Message{Content: "ok"}, api.Message{Content: "all done"})
	m.policy.SetMode(agent.ModeAutoEdit)
	cmd := m.submit("start")
	m.submit("also do this")
	if m.submit("/new"); len(m.queued) != 1 {
		t.Fatalf("queued = %q", m.queued)
	}
	run(t, m, cmd)
	second := (*requests)[1].Messages
	if last := second[len(second)-1]; last.Role != "user" || last.Content != "also do this" {
		t.Errorf("last message = %+v", last)
	}

	m.submit("next")
	m.submit("not sent yet")
	m.cancelCurrentRequest()
	if m.textarea.Value() != "not sent yet" || len(m.queued) != 0 {
		t.Errorf("input = %q, queued = %q", m.textarea.Value(), m.queued)
	}
}

func TestAskUser(t *testing.T) {
	question := toolCalls(tool("c1", "ask_user", `{"question":"Which one?","options":["red","blue"]}`))
	m, requests := newLoopModel(t, question, question, api.Message{Content: "ok"})
	run(t, m, m.submit("paint"))
	if m.question == nil || !strings.Contains(m.renderFooter(), "2. blue") {
		t.Fatal("the question is not shown")
	}
	run(t, m, m.submit("2"))
	last := func(i int) string { msgs := (*requests)[i].Messages; return msgs[len(msgs)-1].Content }
	if got := last(1); !strings.HasSuffix(got, "blue") {
		t.Errorf("answer = %q", got)
	}
	run(t, m, m.submit("/green, please"))
	if got := last(2); !strings.HasSuffix(got, "/green, please") {
		t.Errorf("answer = %q", got)
	}
}

func TestDecliningAQuestionReturnsControl(t *testing.T) {
	m, _ := newLoopModel(t, toolCalls(tool("c1", "ask_user", `{"question":"?"}`), tool("c2", "list_directory", `{"path":"."}`)))
	run(t, m, m.submit("go"))
	m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.question != nil || m.loading || len(m.pendingToolCalls) != 0 {
		t.Error("the question is still open")
	}
	if n := len(m.messages); m.messages[n-1].ToolCallID != "c2" || m.messages[n-2].ToolCallID != "c1" {
		t.Errorf("unanswered calls: %+v", m.messages)
	}
}

func TestImageIsAttachedAndStored(t *testing.T) {
	t.Chdir(t.TempDir())
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 2, 2))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile("shot.png", buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	m, _ := newLoopModel(t)
	m.textarea.SetValue("これ見て @shot.png")
	m.updateCompletionState()
	m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m.cancelCurrentRequest()
	stored, err := session.Load(m.SessionID())
	if err != nil {
		t.Fatal(err)
	}
	images := stored.Messages[len(stored.Messages)-1].Images
	if len(images) != 1 || !bytes.Equal(images[0].Data, buf.Bytes()) {
		t.Errorf("images = %+v", images)
	}
}

func TestCustomCommandWithShellOutput(t *testing.T) {
	t.Chdir(t.TempDir())
	m, requests := newLoopModel(t, api.Message{Content: "ok"})
	m.config.Tools.SandboxMode = "off"
	m.config.Tools.DenyCommands = []string{"git push"}
	cmd := customcmd.Command{Name: "x", Path: filepath.Join("x.md"), Template: "A !`echo out-$1` B !`git push`"}
	run(t, m, m.runCustomCommand(cmd, []string{"7"}))
	msgs := (*requests)[0].Messages
	if got := msgs[len(msgs)-1].Content; !strings.HasPrefix(got, "A out-7 B [not executed: ") {
		t.Errorf("prompt = %q", got)
	}
}

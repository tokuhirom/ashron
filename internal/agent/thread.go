package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/subagent"
	"github.com/tokuhirom/ashron/internal/thread"
)

const threadMaxTurns = 200

// orchestratorExcluded lists tools that the orchestrator does not get besides
// the edit tools: it has threads instead of subagents.
var orchestratorExcluded = map[string]bool{
	"spawn_subagent": true, "send_subagent_input": true, "wait_subagent": true,
	"list_subagents": true, "get_subagent_log": true, "close_subagent": true,
}

// EnableThreads turns the agent into an orchestrator that delegates to threads.
// EnableSubagents has to be called before, because threads share its settings.
func (a *Agent) EnableThreads(m *thread.Manager) {
	a.Threads = m
	a.ToolFilter = func(name string) bool { return !IsEditTool(name) && !orchestratorExcluded[name] }
	m.SetRunner(a.runThread)
}

// DisableThreads turns an orchestrator back into an ordinary agent.
func (a *Agent) DisableThreads() { a.Threads, a.ToolFilter = nil, nil }

func (a *Agent) runThread(ctx context.Context, task thread.Task) ([]api.Message, error) {
	def := subagent.Definition{Edit: true}
	if task.Agent != "" {
		var err error
		if def, err = subagent.Find(task.Agent); err != nil {
			return task.Messages, err
		}
	}
	sub, err := a.derive(def)
	if err != nil {
		return task.Messages, err
	}
	sub.MaxTurns = threadMaxTurns
	sub.Dir = task.Dir
	sub.Policy = a.Policy.ForWorktree(task.Dir)
	sub.Snapshots = nil // they cover the user's files, which a thread does not touch

	messages := task.Messages
	if len(messages) == 0 || messages[0].Role != "system" {
		messages = append([]api.Message{api.NewSystemMessage(threadSystemPrompt(&a.subagentCfg.Config.Tools, def, task.Dir))}, messages...)
	}
	events := sub.backgroundEvents(task.ID, task.OnText)
	events.Incoming = task.Incoming
	return sub.Run(ctx, messages, events)
}

// ThreadNews returns a message that tells the orchestrator which threads have
// ended a run. See thread.Manager.TakeUnread for wake.
func (a *Agent) ThreadNews(wake bool) (api.Message, []thread.Snapshot) {
	if a.Threads == nil {
		return api.Message{}, nil
	}
	ended := a.Threads.TakeUnread(wake)
	if len(ended) == 0 {
		return api.Message{}, nil
	}
	lines := make([]string, len(ended))
	for i, t := range ended {
		lines[i] = fmt.Sprintf("- %s: %s", t.ID, t.Status)
	}
	return api.NewSystemMessage("These threads are not running any more:\n" + strings.Join(lines, "\n") +
		"\nRead their reports with read_thread, then decide on the next step."), ended
}

package agent

import (
	"context"
	"fmt"
	"strings"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
	contextmgr "github.com/tokuhirom/ashron/internal/context"
	"github.com/tokuhirom/ashron/internal/subagent"
)

const subagentMaxTurns = 100

// subagentExcluded lists tools that subagents do not get. They cannot start
// subagents of their own, and the notes and todos belong to the main agent.
var subagentExcluded = map[string]bool{
	"spawn_subagent": true, "send_subagent_input": true, "wait_subagent": true,
	"list_subagents": true, "get_subagent_log": true, "close_subagent": true,
	"memory_write": true, "scratchpad_write": true, "scratchpad_read": true,
	"update_todos": true,
}

// SubagentConfig configures the subagents of an agent.
type SubagentConfig struct {
	// Config provides the models that agent definitions may name.
	Config *config.Config
	// Approve asks the user about a call of a subagent or thread that its policy
	// does not approve automatically. It is called from the goroutine of the
	// subagent. Without it such calls are rejected.
	Approve func(ctx context.Context, id string, policy *Policy, tc api.ToolCall) (bool, error)
}

// EnableSubagents lets the agent run subagents. They share its tools and
// policy, and its model unless their definition names another one.
func (a *Agent) EnableSubagents(cfg SubagentConfig) {
	// The front end changes the active model in its own copy.
	own := *cfg.Config
	cfg.Config = &own
	a.subagentCfg = cfg
	a.Subagents = subagent.NewManager(a.runSubagent)
}

func (a *Agent) runSubagent(ctx context.Context, task subagent.Task) ([]api.Message, error) {
	sub, err := a.derive(task.Agent)
	if err != nil {
		return task.Messages, err
	}
	sub.MaxTurns = subagentMaxTurns

	messages := task.Messages
	if len(messages) == 0 || messages[0].Role != "system" {
		messages = append([]api.Message{api.NewSystemMessage(subagentSystemPrompt(&a.subagentCfg.Config.Tools, task.Agent))}, messages...)
	}
	return sub.Run(ctx, messages, sub.backgroundEvents(task.ID, task.OnText))
}

// derive returns an agent of the given kind that works on its own, beside a.
func (a *Agent) derive(def subagent.Definition) (*Agent, error) {
	sub := *a
	sub.Subagents = nil
	sub.Threads = nil
	sub.Scratchpad = nil
	sub.CanAsk = false
	sub.NoInstructions = !def.Edit
	sub.ToolFilter = func(name string) bool {
		return !subagentExcluded[name] && (def.Edit || !IsEditTool(name)) && def.AllowsTool(name)
	}
	cfg := a.subagentCfg.Config
	if def.Model != "" {
		_, provider, model, err := cfg.FindModel(def.Model)
		if err != nil {
			return nil, fmt.Errorf("agent %s: %w", def.Name, err)
		}
		ctxCfg := &cfg.DefaultContext
		if model.Context != nil {
			ctxCfg = model.Context
		}
		sub.Client, sub.MaxTokens = api.NewClient(provider, model, ctxCfg), ctxCfg.MaxTokens
		sub.Context = contextmgr.NewManager(ctxCfg)
	} else {
		sub.Context = a.Context.Clone()
	}
	return &sub, nil
}

// backgroundEvents logs what the agent does and passes its requests on.
func (a *Agent) backgroundEvents(id string, onText func(string)) Events {
	events := Events{
		Text: onText,
		ToolStart: func(tc api.ToolCall) {
			onText(fmt.Sprintf("\n[%s %s]\n", tc.Function.Name, tc.Function.Arguments))
		},
	}
	if approve := a.subagentCfg.Approve; approve != nil {
		events.Approve = func(ctx context.Context, tc api.ToolCall) (bool, error) { return approve(ctx, id, a.Policy, tc) }
	}
	return events
}

// SubagentReminder returns a message for the model when it is about to finish
// although it has not looked at the outcome of some of its subagents. It reminds
// of each only once, so the model may decide to leave them alone.
func (a *Agent) SubagentReminder() (api.Message, bool) {
	if a.Subagents == nil {
		return api.Message{}, false
	}
	open := a.Subagents.Uncollected()
	if len(open) == 0 {
		return api.Message{}, false
	}
	names := make([]string, len(open))
	for i, s := range open {
		names[i] = fmt.Sprintf("%s (%s, %s)", s.ID, s.Agent, s.Status)
	}
	return api.NewSystemMessage("You have not collected the outcome of these subagents: " + strings.Join(names, ", ") +
		". Call wait_subagent for them and take their reports into account, or close the ones you no longer need. Then give your final answer."), true
}

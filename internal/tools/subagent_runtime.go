package tools

import (
	"sync"

	"github.com/tokuhirom/ashron/internal/subagent"
)

var (
	subagentMu      sync.RWMutex
	subagentManager *subagent.Manager
)

// ConfigureSubagents sets the manager that the subagent tools work with.
func ConfigureSubagents(mgr *subagent.Manager) {
	subagentMu.Lock()
	defer subagentMu.Unlock()
	subagentManager = mgr
}

func getSubagentManager() *subagent.Manager {
	subagentMu.RLock()
	defer subagentMu.RUnlock()
	return subagentManager
}

// SubagentSummary is a lightweight view of a running subagent for the TUI.
type SubagentSummary struct {
	ID       string
	Agent    string
	LastLine string
}

// GetSubagentsSummary returns summaries of all currently running subagents.
// Safe to call from any goroutine; intended for TUI polling.
func GetSubagentsSummary() []SubagentSummary {
	mgr := getSubagentManager()
	if mgr == nil {
		return nil
	}
	raw := mgr.GetRunningSummary()
	out := make([]SubagentSummary, len(raw))
	for i, s := range raw {
		out[i] = SubagentSummary{ID: s.ID, Agent: s.Agent, LastLine: s.LastLine}
	}
	return out
}

// CancelAllRunningSubagents cancels and closes all currently running subagents.
// Returns how many subagents were cancelled.
func CancelAllRunningSubagents() int {
	mgr := getSubagentManager()
	if mgr == nil {
		return 0
	}
	return mgr.CancelRunning()
}

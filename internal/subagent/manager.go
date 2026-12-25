package subagent

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tokuhirom/ashron/internal/api"
)

type AgentStatus string

const (
	AgentStatusIdle      AgentStatus = "idle"
	AgentStatusRunning   AgentStatus = "running"
	AgentStatusCompleted AgentStatus = "completed"
	AgentStatusFailed    AgentStatus = "failed"
	AgentStatusCanceled  AgentStatus = "canceled"
)

type AgentSnapshot struct {
	ID         string      `json:"id"`
	Agent      string      `json:"agent"`
	Status     AgentStatus `json:"status"`
	CreatedAt  time.Time   `json:"created_at"`
	UpdatedAt  time.Time   `json:"updated_at"`
	LastOutput string      `json:"last_output,omitempty"`
	LastError  string      `json:"last_error,omitempty"`
}

// AgentSummary is a lightweight view of a running subagent, used for live status display.
type AgentSummary struct {
	ID       string
	Agent    string
	Status   AgentStatus
	LastLine string
}

type managerAgent struct {
	id        string
	seq       uint64
	def       Definition
	status    AgentStatus
	messages  []api.Message
	createdAt time.Time
	updatedAt time.Time
	output    string
	err       string
	cancel    context.CancelFunc
	done      chan struct{}
	// collected is set once the main agent has seen the outcome or has been
	// reminded of it.
	collected bool

	// logMu guards logBuf; written by the stream goroutine, read by external callers.
	logMu  sync.Mutex
	logBuf strings.Builder
}

// Task is what a Runner has to work on.
type Task struct {
	ID       string
	Agent    Definition
	Messages []api.Message
	// OnText receives the model's text as it arrives.
	OnText func(string)
}

// Runner works on a conversation until the model is done and returns it with
// everything that was added.
type Runner func(ctx context.Context, task Task) ([]api.Message, error)

// runTimeout stops subagents that never finish.
const runTimeout = 30 * time.Minute

// maxRunning limits how many subagents work at the same time.
const maxRunning = 6

type Manager struct {
	mu     sync.RWMutex
	run    Runner
	agents map[string]*managerAgent
	nextID uint64
}

func NewManager(run Runner) *Manager {
	return &Manager{
		run:    run,
		agents: make(map[string]*managerAgent),
	}
}

// SetRunner changes how subagents are run from now on. Those that are running
// already are not affected.
func (m *Manager) SetRunner(run Runner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.run = run
}

// Spawn starts a subagent of the given kind.
func (m *Manager) Spawn(def Definition, prompt string) (string, error) {
	if strings.TrimSpace(prompt) == "" {
		return "", fmt.Errorf("prompt is required")
	}

	seq := atomic.AddUint64(&m.nextID, 1)
	id := fmt.Sprintf("subagent-%d", seq)
	now := time.Now()
	ag := &managerAgent{
		id:        id,
		seq:       seq,
		def:       def,
		status:    AgentStatusIdle,
		messages:  []api.Message{api.NewUserMessage(prompt)},
		createdAt: now,
		updatedAt: now,
		done:      make(chan struct{}),
	}

	m.mu.Lock()
	m.agents[id] = ag
	m.mu.Unlock()

	if err := m.startRun(id); err != nil {
		_ = m.Close(id)
		return "", err
	}
	return id, nil
}

func (m *Manager) SendInput(id, input string) error {
	if strings.TrimSpace(input) == "" {
		return fmt.Errorf("input is required")
	}

	m.mu.Lock()
	ag, ok := m.agents[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("subagent not found: %s", id)
	}
	if ag.status == AgentStatusRunning {
		m.mu.Unlock()
		return fmt.Errorf("subagent is still running: %s", id)
	}
	if err := m.checkCapacity(); err != nil {
		m.mu.Unlock()
		return err
	}
	ag.messages = append(ag.messages, api.NewUserMessage(input))
	ag.done = make(chan struct{})
	ag.collected = false
	ag.output = ""
	ag.err = ""
	ag.updatedAt = time.Now()
	m.mu.Unlock()

	return m.startRun(id)
}

// Wait blocks until the subagent finished or the timeout passed.
func (m *Manager) Wait(id string, timeout time.Duration) (AgentSnapshot, bool, error) {
	return m.WaitContext(context.Background(), id, timeout)
}

// WaitContext is Wait that also returns when ctx is cancelled.
func (m *Manager) WaitContext(ctx context.Context, id string, timeout time.Duration) (AgentSnapshot, bool, error) {
	m.mu.RLock()
	ag, ok := m.agents[id]
	if !ok {
		m.mu.RUnlock()
		return AgentSnapshot{}, false, fmt.Errorf("subagent not found: %s", id)
	}
	done := ag.done
	m.mu.RUnlock()

	if timeout <= 0 {
		timeout = 30 * time.Second
	}

	select {
	case <-ctx.Done():
		return AgentSnapshot{}, false, ctx.Err()
	case <-done:
		m.mu.Lock()
		ag.collected = true
		m.mu.Unlock()
		s, err := m.Snapshot(id)
		return s, false, err
	case <-time.After(timeout):
		s, err := m.Snapshot(id)
		return s, true, err
	}
}

// Uncollected returns the subagents whose outcome the main agent has not seen
// yet. Each run of a subagent is reported only once.
func (m *Manager) Uncollected() []AgentSnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []AgentSnapshot
	for _, ag := range m.sorted() {
		if !ag.collected {
			ag.collected = true
			out = append(out, ag.snapshot())
		}
	}
	return out
}

// CancelRunning stops and removes all running subagents and returns their number.
func (m *Manager) CancelRunning() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, ag := range m.agents {
		if ag.status == AgentStatusRunning {
			ag.cancel()
			delete(m.agents, id)
			n++
		}
	}
	return n
}

// sorted returns the subagents in the order they were spawned. The caller holds mu.
func (m *Manager) sorted() []*managerAgent {
	out := make([]*managerAgent, 0, len(m.agents))
	for _, ag := range m.agents {
		out = append(out, ag)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].seq < out[j].seq })
	return out
}

// checkCapacity fails when no more subagents may run. The caller holds mu.
func (m *Manager) checkCapacity() error {
	n := 0
	for _, ag := range m.agents {
		if ag.status == AgentStatusRunning {
			n++
		}
	}
	if n >= maxRunning {
		return fmt.Errorf("%d subagents are already running; wait for one of them first", n)
	}
	return nil
}

func (ag *managerAgent) snapshot() AgentSnapshot {
	return AgentSnapshot{
		ID:         ag.id,
		Agent:      ag.def.Name,
		Status:     ag.status,
		CreatedAt:  ag.createdAt,
		UpdatedAt:  ag.updatedAt,
		LastOutput: ag.output,
		LastError:  ag.err,
	}
}

func (m *Manager) Snapshot(id string) (AgentSnapshot, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ag, ok := m.agents[id]
	if !ok {
		return AgentSnapshot{}, fmt.Errorf("subagent not found: %s", id)
	}
	return ag.snapshot(), nil
}

func (m *Manager) List() []AgentSnapshot {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]AgentSnapshot, 0, len(m.agents))
	for _, ag := range m.sorted() {
		out = append(out, ag.snapshot())
	}
	return out
}

func (m *Manager) Close(id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	ag, ok := m.agents[id]
	if !ok {
		return fmt.Errorf("subagent not found: %s", id)
	}
	if ag.cancel != nil {
		ag.cancel()
	}
	delete(m.agents, id)
	return nil
}

// GetLog returns the accumulated streaming log for the given agent (may be partial if still running).
func (m *Manager) GetLog(id string) (string, error) {
	m.mu.RLock()
	ag, ok := m.agents[id]
	m.mu.RUnlock()
	if !ok {
		return "", fmt.Errorf("subagent not found: %s", id)
	}
	ag.logMu.Lock()
	log := ag.logBuf.String()
	ag.logMu.Unlock()
	return log, nil
}

// GetRunningSummary returns a lightweight summary of all currently running agents.
func (m *Manager) GetRunningSummary() []AgentSummary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []AgentSummary
	for _, ag := range m.sorted() {
		if ag.status == AgentStatusRunning {
			ag.logMu.Lock()
			log := ag.logBuf.String()
			ag.logMu.Unlock()
			out = append(out, AgentSummary{
				ID:       ag.id,
				Agent:    ag.def.Name,
				Status:   ag.status,
				LastLine: lastNonEmptyLine(log),
			})
		}
	}
	return out
}

func lastNonEmptyLine(s string) string {
	s = strings.TrimRight(s, "\n")
	if idx := strings.LastIndex(s, "\n"); idx >= 0 {
		s = s[idx+1:]
	}
	return strings.TrimSpace(s)
}

func (m *Manager) startRun(id string) error {
	m.mu.Lock()
	ag, ok := m.agents[id]
	if !ok {
		m.mu.Unlock()
		return fmt.Errorf("subagent not found: %s", id)
	}
	if ag.status != AgentStatusRunning {
		if err := m.checkCapacity(); err != nil {
			m.mu.Unlock()
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), runTimeout)
	run, def := m.run, ag.def
	ag.cancel = cancel
	ag.status = AgentStatusRunning
	ag.updatedAt = time.Now()
	done := ag.done
	messages := make([]api.Message, len(ag.messages))
	copy(messages, ag.messages)
	m.mu.Unlock()

	go func() {
		defer close(done)
		defer cancel()

		result, err := run(ctx, Task{ID: id, Agent: def, Messages: messages, OnText: func(text string) {
			ag.logMu.Lock()
			ag.logBuf.WriteString(text)
			ag.logMu.Unlock()
		}})

		m.mu.Lock()
		defer m.mu.Unlock()
		ag.updatedAt = time.Now()
		if len(result) > 0 {
			ag.messages = result
		}
		if n := len(result); n > len(messages) && result[n-1].Role == "assistant" {
			ag.output = strings.TrimSpace(result[n-1].Content)
		}
		switch {
		case ctx.Err() == context.DeadlineExceeded:
			ag.status, ag.err = AgentStatusFailed, "subagent timed out"
		case ctx.Err() != nil:
			ag.status = AgentStatusCanceled
		case err != nil:
			ag.status, ag.err = AgentStatusFailed, err.Error()
		default:
			ag.status = AgentStatusCompleted
		}
	}()

	return nil
}

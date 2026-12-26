// Package thread runs the threads of the orchestrator. A thread is an agent
// with a conversation of its own that works in its own Git worktree, on its own
// branch. Unlike subagents, threads are kept until they are closed, and they
// survive a restart.
package thread

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/session"
	"github.com/tokuhirom/ashron/internal/subagent"
)

// Status is what a thread is doing.
type Status string

const (
	StatusRunning  Status = "running"
	StatusFinished Status = "finished" // waits for the next message
	StatusFailed   Status = "failed"
	StatusStopped  Status = "stopped" // by the user, the orchestrator or the end of ashron
)

const (
	// maxRunning limits how many threads work at the same time.
	maxRunning = 6
	maxLog     = 64 * 1024
)

// record is what is stored of a thread.
type record struct {
	Number int    `json:"number"`
	ID     string `json:"id"`
	Title  string `json:"title"`
	Agent  string `json:"agent,omitempty"`
	Status Status `json:"status"`

	Repo    string `json:"repo"`     // top of the user's working tree
	Dir     string `json:"dir"`      // top of the thread's working tree
	GitDir  string `json:"git_dir"`  // of the thread's working tree
	WorkDir string `json:"work_dir"` // where in Dir the thread works
	Branch  string `json:"branch"`

	CreatedAt time.Time     `json:"created_at"`
	UpdatedAt time.Time     `json:"updated_at"`
	Report    string        `json:"report,omitempty"`
	Error     string        `json:"error,omitempty"`
	Messages  []api.Message `json:"messages"`
	// Queue holds messages that the thread has not received yet.
	Queue []string `json:"queue,omitempty"`
	// Unread is set when the thread has ended a run and the orchestrator does
	// not know yet.
	Unread bool `json:"unread,omitempty"`
}

type thread struct {
	record
	cancel context.CancelFunc
	done   chan struct{} // closed when the current run has ended
	log    []byte
}

// Snapshot describes a thread at one moment.
type Snapshot struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	Agent     string    `json:"agent,omitempty"`
	Status    Status    `json:"status"`
	Branch    string    `json:"branch"`
	Dir       string    `json:"-"`
	UpdatedAt time.Time `json:"updated_at"`
	Report    string    `json:"-"`
	Error     string    `json:"error,omitempty"`
	Queued    int       `json:"queued_messages,omitempty"`
	// Activity is the last line the thread has printed.
	Activity string `json:"-"`
}

// Task is what a Runner has to work on.
type Task struct {
	ID       string
	Agent    string
	Dir      string
	Messages []api.Message
	// OnText receives the model's text as it arrives.
	OnText func(string)
	// Incoming returns messages that have arrived since the last call.
	Incoming func() []api.Message
}

// Runner works on a conversation until the model is done and returns it with
// everything that was added.
type Runner func(ctx context.Context, task Task) ([]api.Message, error)

// Manager owns the threads of one session.
type Manager struct {
	session string
	repo    gitDir
	prefix  string // the working directory, relative to the top of the repository
	store   string

	// gitMu keeps operations on the user's repository apart. It is never taken
	// while mu is held.
	gitMu sync.Mutex

	mu      sync.Mutex
	run     Runner
	threads []*thread
	last    int
	closing bool
}

func dataDir() string { return filepath.Dir(session.DataDir()) }

func storeDir(sessionID string) string { return filepath.Join(dataDir(), "threads", sessionID) }

// Open returns the manager for a session and loads its threads. dir has to be in
// a Git repository that has a commit.
func Open(sessionID, dir string) (*Manager, error) {
	g := gitDir{root: dir}
	top, err := g.line("rev-parse", "--show-toplevel")
	if err != nil {
		return nil, fmt.Errorf("the orchestrator needs a Git repository: %w", err)
	}
	if _, err := g.line("rev-parse", "--verify", "HEAD"); err != nil {
		return nil, errors.New("the orchestrator needs a Git repository with at least one commit, because every thread works on its own branch")
	}
	prefix, err := g.line("rev-parse", "--show-prefix")
	if err != nil {
		return nil, err
	}
	m := &Manager{session: sessionID, repo: gitDir{root: top}, prefix: filepath.FromSlash(prefix), store: storeDir(sessionID)}
	if err := m.load(); err != nil {
		return nil, err
	}
	for _, t := range m.threads {
		if t.Repo != top {
			return nil, fmt.Errorf("the threads of this session belong to %s; start ashron there", t.Repo)
		}
	}
	return m, nil
}

func (m *Manager) load() error {
	files, err := filepath.Glob(filepath.Join(m.store, "*.json"))
	if err != nil {
		return err
	}
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			return err
		}
		t := &thread{done: make(chan struct{})}
		if err := json.Unmarshal(data, &t.record); err != nil {
			return fmt.Errorf("read %s: %w", file, err)
		}
		close(t.done)
		if t.Status == StatusRunning {
			t.Status, t.Unread = StatusStopped, true
			t.Error = "ashron ended while the thread was working"
		}
		m.threads = append(m.threads, t)
		m.last = max(m.last, t.Number)
	}
	slices.SortFunc(m.threads, func(a, b *thread) int { return a.Number - b.Number })
	return nil
}

// save writes the state of a thread. The caller holds mu.
func (m *Manager) save(t *thread) {
	err := func() error {
		if err := os.MkdirAll(m.store, 0o700); err != nil {
			return err
		}
		data, err := json.Marshal(t.record)
		if err != nil {
			return err
		}
		file := m.file(t)
		if err := os.WriteFile(file+".tmp", data, 0o600); err != nil {
			return err
		}
		return os.Rename(file+".tmp", file)
	}()
	if err != nil {
		slog.Warn("Failed to save a thread", slog.String("id", t.ID), slog.Any("error", err))
	}
}

func (m *Manager) file(t *thread) string { return filepath.Join(m.store, t.ID+".json") }

// SetRunner changes how threads are run from now on. Those that are running
// already are not affected.
func (m *Manager) SetRunner(run Runner) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.run = run
}

// find returns a thread. The caller holds mu.
func (m *Manager) find(id string) (*thread, error) {
	for _, t := range m.threads {
		if t.ID == id {
			return t, nil
		}
	}
	return nil, fmt.Errorf("there is no thread %q", id)
}

// checkCapacity fails when no more threads may run. The caller holds mu.
func (m *Manager) checkCapacity() error {
	if m.closing {
		return errors.New("ashron is ending")
	}
	n := 0
	for _, t := range m.threads {
		if t.Status == StatusRunning {
			n++
		}
	}
	if n >= maxRunning {
		return fmt.Errorf("%d threads are already running; wait until one of them has finished", n)
	}
	return nil
}

// Start creates a thread and lets it work on the prompt. dirty reports whether
// the user has uncommitted changes, which the thread does not see. agent names
// an agent definition and may be empty.
func (m *Manager) Start(title, prompt, agent string) (snap Snapshot, dirty bool, err error) {
	title = strings.Join(strings.Fields(title), " ")
	if title == "" || strings.TrimSpace(prompt) == "" {
		return snap, false, errors.New("title and prompt are required")
	}
	if agent != "" {
		if _, err := subagent.Find(agent); err != nil {
			return snap, false, err
		}
	}
	m.mu.Lock()
	err = m.checkCapacity()
	m.mu.Unlock()
	if err != nil {
		return snap, false, err
	}

	t, dirty, err := m.create(title, agent)
	if err != nil {
		return snap, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.threads = append(m.threads, t)
	t.Queue = []string{prompt}
	if err := m.checkCapacity(); err != nil {
		// Others were started in the meantime.
		t.Status, t.Error = StatusStopped, err.Error()
		m.save(t)
		return t.snapshot(), dirty, fmt.Errorf("%s was created but not started: %w", t.ID, err)
	}
	m.start(t)
	return t.snapshot(), dirty, nil
}

// create makes the branch and the worktree.
func (m *Manager) create(title, agent string) (*thread, bool, error) {
	m.gitMu.Lock()
	defer m.gitMu.Unlock()

	var id, branch, dir string
	var number int
	for {
		m.mu.Lock()
		m.last++
		number = m.last
		m.mu.Unlock()
		id = fmt.Sprintf("thread-%d", number)
		branch = "ashron/" + m.session + "/" + id
		dir = filepath.Join(dataDir(), "worktrees", m.session, id)
		_, err := m.repo.run("show-ref", "--verify", "--quiet", "refs/heads/"+branch)
		if _, statErr := os.Lstat(dir); err != nil && os.IsNotExist(statErr) {
			break // left over from a closed thread otherwise
		}
	}
	status, err := m.repo.run("status", "--porcelain")
	if err != nil {
		return nil, false, err
	}
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		return nil, false, err
	}
	if _, err := m.repo.run("worktree", "add", "--quiet", "-b", branch, dir, "HEAD"); err != nil {
		return nil, false, err
	}
	// Policies and Git compare resolved paths.
	if real, err := filepath.EvalSymlinks(dir); err == nil {
		dir = real
	}
	store, err := gitDir{root: dir}.line("rev-parse", "--absolute-git-dir")
	if err != nil {
		return nil, false, err
	}
	workDir := filepath.Join(dir, m.prefix)
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		return nil, false, err
	}
	now := time.Now()
	return &thread{record: record{
		Number: number, ID: id, Title: title, Agent: agent,
		Repo: m.repo.root, Dir: dir, GitDir: store, WorkDir: workDir, Branch: branch,
		CreatedAt: now, UpdatedAt: now,
	}}, strings.TrimSpace(status) != "", nil
}

// Send gives a thread another message. A running thread receives it before its
// next step; any other one starts to work again.
func (m *Manager) Send(id, text string) (queued bool, err error) {
	if strings.TrimSpace(text) == "" {
		return false, errors.New("the message is empty")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.find(id)
	if err != nil {
		return false, err
	}
	if t.Status != StatusRunning {
		if err := m.checkCapacity(); err != nil {
			return false, err
		}
		if _, err := os.Stat(t.WorkDir); err != nil {
			return false, fmt.Errorf("the working directory of %s is gone: %w", id, err)
		}
	}
	t.Queue = append(t.Queue, text)
	if t.Status == StatusRunning {
		m.save(t)
		return true, nil
	}
	m.start(t)
	return false, nil
}

// deliver moves the queue into messages. The caller holds mu.
func (t *thread) deliver() []api.Message {
	var out []api.Message
	for _, text := range t.Queue {
		out = append(out, api.NewUserMessage(text))
	}
	t.Queue = nil
	return out
}

// start begins a run that works on the queue. The caller holds mu.
func (m *Manager) start(t *thread) {
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel, t.done = cancel, make(chan struct{})
	t.Status, t.Report, t.Error, t.Unread = StatusRunning, "", "", false
	t.UpdatedAt = time.Now()
	t.Messages = append(api.RepairToolPairs(t.Messages), t.deliver()...)
	m.save(t)
	go m.work(ctx, t, m.run, t.done)
}

func (m *Manager) work(ctx context.Context, t *thread, run Runner, done chan struct{}) {
	defer close(done)
	m.mu.Lock()
	defer m.mu.Unlock()
	defer t.cancel()
	for {
		task := Task{ID: t.ID, Agent: t.Agent, Dir: t.WorkDir, Messages: slices.Clone(t.Messages),
			OnText: func(s string) {
				m.mu.Lock()
				defer m.mu.Unlock()
				t.log = append(t.log, s...)
				if over := len(t.log) - maxLog; over > maxLog { // trim in batches
					t.log = append(t.log[:0], t.log[over:]...)
				}
			},
			Incoming: func() []api.Message {
				m.mu.Lock()
				defer m.mu.Unlock()
				return t.deliver()
			},
		}
		m.mu.Unlock()
		var result []api.Message
		err := errors.New("threads are not configured")
		if run != nil {
			result, err = run(ctx, task)
		}
		commitErr := t.commit()
		m.mu.Lock()

		if len(result) > 0 {
			t.Messages = result
		}
		if err == nil && commitErr == nil && ctx.Err() == nil && len(t.Queue) > 0 {
			t.Messages = append(t.Messages, t.deliver()...)
			m.save(t)
			continue
		}

		t.UpdatedAt, t.Unread = time.Now(), true
		if n := len(t.Messages); n > 0 && t.Messages[n-1].Role == "assistant" {
			t.Report = strings.TrimSpace(t.Messages[n-1].Content)
		}
		switch {
		case ctx.Err() != nil:
			t.Status = StatusStopped
		case err != nil:
			t.Status, t.Error = StatusFailed, err.Error()
		default:
			t.Status = StatusFinished
		}
		if commitErr != nil {
			if t.Status == StatusFinished {
				t.Status = StatusFailed
			}
			t.Error = strings.TrimPrefix(t.Error+"; "+commitErr.Error(), "; ")
		}
		m.save(t)
		return
	}
}

func (r *record) git() gitDir { return gitDir{root: r.Dir, store: r.GitDir} }

// commit records everything the thread has changed on its branch. It uses only
// fields that never change, so the caller need not hold mu.
func (r *record) commit() error {
	g := r.git()
	if branch, err := g.line("symbolic-ref", "--short", "HEAD"); err != nil || branch != r.Branch {
		return fmt.Errorf("the changes are not committed, because the worktree %s is not on the branch %s any more", r.Dir, r.Branch)
	}
	open, err := g.unresolved()
	if err != nil {
		return fmt.Errorf("the changes are not committed: %w", err)
	}
	if len(open) > 0 {
		return fmt.Errorf("the changes are not committed, because there are still conflict markers in %s", strings.Join(open, ", "))
	}
	if _, err := g.run("add", "--all"); err != nil {
		return fmt.Errorf("the changes are not committed: %w", err)
	}
	_, noMerge := g.run("rev-parse", "--quiet", "--verify", "MERGE_HEAD")
	if _, err := g.run("diff", "--cached", "--quiet"); err == nil && noMerge != nil {
		return nil // nothing has changed
	}
	message := r.Title
	if noMerge == nil {
		message = "Resolve conflicts of " + r.Branch
	}
	if err := g.commit(message); err != nil {
		return fmt.Errorf("the changes are not committed: %w", err)
	}
	return nil
}

func (t *thread) snapshot() Snapshot {
	activity := strings.TrimRight(string(t.log[max(0, len(t.log)-2000):]), "\n \t")
	activity = strings.ToValidUTF8(activity[strings.LastIndex(activity, "\n")+1:], "")
	return Snapshot{
		ID: t.ID, Title: t.Title, Agent: t.Agent, Status: t.Status, Branch: t.Branch, Dir: t.WorkDir,
		UpdatedAt: t.UpdatedAt, Report: t.Report, Error: t.Error, Queued: len(t.Queue), Activity: activity,
	}
}

// List returns all threads in the order they were started.
func (m *Manager) List() []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Snapshot, len(m.threads))
	for i, t := range m.threads {
		out[i] = t.snapshot()
	}
	return out
}

// Get returns one thread.
func (m *Manager) Get(id string) (Snapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.find(id)
	if err != nil {
		return Snapshot{}, err
	}
	return t.snapshot(), nil
}

// Log returns the latest output of a thread since ashron was started.
func (m *Manager) Log(id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.find(id)
	if err != nil {
		return "", err
	}
	return strings.ToValidUTF8(string(t.log), ""), nil
}

// MarkRead notes that the orchestrator knows the outcome of a thread.
func (m *Manager) MarkRead(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, err := m.find(id); err == nil && t.Unread {
		t.Unread = false
		m.save(t)
	}
}

// TakeUnread returns the threads whose runs have ended since the last call and
// that the orchestrator has not looked at. With wake it returns them only if
// one of them ended by itself: what the user has stopped is no reason to go on.
func (m *Manager) TakeUnread(wake bool) []Snapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	if wake && !slices.ContainsFunc(m.threads, func(t *thread) bool { return t.Unread && t.Status != StatusStopped }) {
		return nil
	}
	var out []Snapshot
	for _, t := range m.threads {
		if t.Unread {
			t.Unread = false
			m.save(t)
			out = append(out, t.snapshot())
		}
	}
	return out
}

// Running returns how many threads are working.
func (m *Manager) Running() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, t := range m.threads {
		if t.Status == StatusRunning {
			n++
		}
	}
	return n
}

// Stop ends the run of a thread and waits until its changes are committed.
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	t, err := m.find(id)
	if err != nil {
		m.mu.Unlock()
		return err
	}
	if t.Status != StatusRunning {
		m.mu.Unlock()
		return fmt.Errorf("%s is not running", id)
	}
	t.cancel()
	done := t.done
	m.mu.Unlock()
	<-done
	return nil
}

// StopAll tells all running threads to stop and returns their number. It does
// not wait for them.
func (m *Manager) StopAll() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, t := range m.threads {
		if t.Status == StatusRunning {
			t.cancel()
			n++
		}
	}
	return n
}

// Shutdown stops all threads and waits until they have saved their work. No
// thread can be started afterwards.
func (m *Manager) Shutdown() {
	m.mu.Lock()
	m.closing = true
	var running []chan struct{}
	for _, t := range m.threads {
		if t.Status == StatusRunning {
			t.cancel()
			running = append(running, t.done)
		}
	}
	m.mu.Unlock()
	timeout := time.After(10 * time.Second)
	for _, done := range running {
		select {
		case <-done:
		case <-timeout:
			slog.Warn("A thread did not stop in time")
			return
		}
	}
}

// idle returns the stored data of a thread that is not running.
func (m *Manager) idle(id string) (record, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, err := m.find(id)
	if err != nil {
		return record{}, err
	}
	if t.Status == StatusRunning {
		return record{}, fmt.Errorf("%s is still running", id)
	}
	return t.record, nil
}

// Diff returns what the branch of a thread would change, as a patch or as a
// summary per file. Changes of a run in progress are not included.
func (m *Manager) Diff(id string, summary bool) (string, error) {
	t, err := m.Get(id)
	if err != nil {
		return "", err
	}
	args := []string{"diff", "--no-ext-diff", "--no-textconv", "--no-color"}
	if summary {
		args = append(args, "--stat")
	}
	return m.repo.run(append(args, "HEAD..."+t.Branch, "--")...)
}

// Merge merges the branch of a thread into the branch that the user has checked
// out. If there are conflicts, the user's files stay as they are, and the thread
// is told to resolve the conflicts on its own branch.
func (m *Manager) Merge(id string) (string, error) {
	t, err := m.idle(id)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(t.Dir); err == nil {
		// After a failed commit, the branch does not have all the changes.
		if err := t.commit(); err != nil {
			return "", err
		}
	}
	m.gitMu.Lock()
	defer m.gitMu.Unlock()

	if n, err := m.repo.ahead(t.Branch); err != nil {
		return "", err
	} else if n == "0" {
		return id + " has no changes that are not merged yet.", nil
	}
	files, err := m.repo.conflicts(t.Branch)
	if err != nil {
		return "", err
	}
	if len(files) > 0 {
		return m.resolve(t, files)
	}
	stat, err := m.Diff(id, true)
	if err != nil {
		return "", err
	}
	if _, err := m.repo.run("merge", "--quiet", "--no-ff", "--no-edit", "-m", "Merge "+id+": "+t.Title, t.Branch); err != nil {
		return "", err
	}
	target, err := m.repo.line("rev-parse", "--abbrev-ref", "HEAD")
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("Merged %s into %s:\n%s", id, target, strings.TrimRight(stat, "\n")), nil
}

// resolve starts the merge in the other direction in the worktree of the thread.
func (m *Manager) resolve(t record, files []string) (string, error) {
	head, err := m.repo.line("rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	g := t.git()
	if _, err := g.run("merge", "--quiet", "--no-ff", "--no-commit", head); err != nil && exitCode(err) != 1 {
		return "", err
	}
	list := strings.Join(files, ", ")
	_, err = m.Send(t.ID, "Your branch conflicts with changes that were made in the meantime. They have been merged into your working directory, "+
		"with conflict markers in: "+list+". Resolve the conflicts so that both sides keep their purpose, remove all markers, and verify the result.")
	if err != nil {
		if _, abortErr := g.run("merge", "--abort"); abortErr != nil {
			err = errors.Join(err, abortErr)
		}
		return "", err
	}
	return fmt.Sprintf("Not merged: there are conflicts in %s. The user's files are unchanged. %s is resolving the conflicts now; merge it again when it has finished.", list, t.ID), nil
}

// Close stops a thread and removes it with its worktree. The branch is kept if
// it has changes that are not merged.
func (m *Manager) Close(id string) (string, error) {
	if err := m.Stop(id); err != nil {
		if _, err := m.Get(id); err != nil {
			return "", err
		}
	}
	t, err := m.idle(id)
	if err != nil {
		return "", err
	}
	m.gitMu.Lock()
	defer m.gitMu.Unlock()
	if _, err := os.Stat(t.Dir); err == nil {
		if err := t.commit(); err != nil {
			return "", fmt.Errorf("%s stays open: %w", id, err)
		}
	}
	if _, err := m.repo.run("worktree", "remove", "--force", t.Dir); err != nil {
		return "", err
	}
	result := "Closed " + id + "."
	if n, err := m.repo.ahead(t.Branch); err != nil {
		return "", err
	} else if n != "0" {
		result += fmt.Sprintf(" Its unmerged changes (%s commits) are on the branch %s.", n, t.Branch)
	} else if _, err := m.repo.run("branch", "--quiet", "-D", t.Branch); err != nil {
		return "", err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.threads = slices.DeleteFunc(m.threads, func(other *thread) bool { return other.ID == id })
	if err := os.Remove(filepath.Join(m.store, id+".json")); err != nil && !os.IsNotExist(err) {
		return "", err
	}
	return result, nil
}

// Discard closes all threads of a session that is about to be deleted. It
// returns what happened to each.
func Discard(sessionID string) ([]string, error) {
	m := &Manager{session: sessionID, store: storeDir(sessionID)}
	if err := m.load(); err != nil {
		return nil, err
	}
	var results []string
	var errs []error
	for _, t := range slices.Clone(m.threads) {
		m.repo = gitDir{root: t.Repo}
		result, err := m.Close(t.ID)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		results = append(results, result)
	}
	return results, errors.Join(errs...)
}

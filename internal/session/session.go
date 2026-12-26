package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/snapshot"
)

// Session holds a persisted conversation.
type Session struct {
	ID         string        `json:"id"`
	CreatedAt  time.Time     `json:"created_at"`
	WorkingDir string        `json:"working_dir"`
	Provider   string        `json:"provider"`
	Model      string        `json:"model"`
	Messages   []api.Message `json:"messages"`
	// Orchestrator is set if the agent delegates to threads.
	Orchestrator bool `json:"orchestrator,omitempty"`
	// Turns are the prompts that can still be undone, oldest first.
	Turns []Turn `json:"turns,omitempty"`
}

// Turn is a prompt of the user and what the agent did because of it.
type Turn struct {
	Prompt string `json:"prompt"`
	// Messages is the length of the conversation before the prompt.
	Messages int             `json:"messages"`
	Steps    []snapshot.Step `json:"steps,omitempty"`
}

// Summary is a lightweight representation of a persisted session.
type Summary struct {
	ID         string
	CreatedAt  time.Time
	WorkingDir string
	Provider   string
	Model      string
	// Title is the beginning of the first prompt.
	Title string
	// LastUsed is when the session was last saved.
	LastUsed time.Time
}

// New creates a new session with a timestamp-based ID.
func New(provider, model string) *Session {
	wd, _ := os.Getwd()
	now := time.Now()
	return &Session{
		ID:         nextSessionID(now),
		CreatedAt:  now,
		WorkingDir: wd,
		Provider:   provider,
		Model:      model,
	}
}

func nextSessionID(now time.Time) string {
	base := now.Format("20060102-150405")
	id := base
	for i := 1; ; i++ {
		path := filepath.Join(DataDir(), id+".json")
		if _, err := os.Stat(path); os.IsNotExist(err) {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, i)
	}
}

// DataDir returns the directory where sessions are stored.
// Follows XDG Base Directory Specification.
func DataDir() string {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return filepath.Join(dir, "ashron", "sessions")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = os.Getenv("HOME")
	}
	return filepath.Join(home, ".local", "share", "ashron", "sessions")
}

// Save persists the session to disk.
func (s *Session) Save() error {
	dir := DataDir()
	if err := os.MkdirAll(dir, 0755); err != nil {
		return fmt.Errorf("create session dir: %w", err)
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal session: %w", err)
	}
	return os.WriteFile(filepath.Join(dir, s.ID+".json"), data, 0644)
}

// Load reads a session from disk by ID.
func Load(sessionID string) (*Session, error) {
	path := filepath.Join(DataDir(), sessionID+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("session %q not found: %w", sessionID, err)
	}
	var s Session
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, fmt.Errorf("parse session %q: %w", sessionID, err)
	}
	return &s, nil
}

// Delete removes a session file by ID.
func Delete(sessionID string) error {
	path := filepath.Join(DataDir(), sessionID+".json")
	if err := os.Remove(path); err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("session %q not found", sessionID)
		}
		return fmt.Errorf("delete session %q: %w", sessionID, err)
	}
	return nil
}

// ListSummaries returns persisted sessions sorted by created_at desc.
func ListSummaries(limit int) ([]Summary, error) {
	dir := DataDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("read session dir: %w", err)
	}

	summaries := make([]Summary, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}

		data, readErr := os.ReadFile(filepath.Join(dir, entry.Name()))
		if readErr != nil {
			continue
		}

		var s Session
		if unmarshalErr := json.Unmarshal(data, &s); unmarshalErr != nil {
			continue
		}

		lastUsed := s.CreatedAt
		if info, err := entry.Info(); err == nil {
			lastUsed = info.ModTime()
		}
		summaries = append(summaries, Summary{
			Title:      title(s.Messages),
			LastUsed:   lastUsed,
			ID:         s.ID,
			CreatedAt:  s.CreatedAt,
			WorkingDir: s.WorkingDir,
			Provider:   s.Provider,
			Model:      s.Model,
		})
	}

	sort.Slice(summaries, func(i, j int) bool {
		return summaries[i].CreatedAt.After(summaries[j].CreatedAt)
	})

	if limit > 0 && len(summaries) > limit {
		return summaries[:limit], nil
	}
	return summaries, nil
}

// Latest returns the most recently used session of a directory.
func Latest(workingDir string) (*Session, error) {
	summaries, err := ListSummaries(0)
	if err != nil {
		return nil, err
	}
	var latest *Summary
	for i, s := range summaries {
		if s.WorkingDir == workingDir && s.Title != "" && (latest == nil || s.LastUsed.After(latest.LastUsed)) {
			latest = &summaries[i]
		}
	}
	if latest == nil {
		return nil, fmt.Errorf("there is no session in %s to continue", workingDir)
	}
	return Load(latest.ID)
}

func title(messages []api.Message) string {
	for _, m := range messages {
		if m.Role != "user" {
			continue
		}
		text := []rune(strings.Join(strings.Fields(m.Content), " "))
		if len(text) > 60 {
			text = append(text[:59], '…')
		}
		return string(text)
	}
	return ""
}

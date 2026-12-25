package context

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/tokuhirom/ashron/internal/api"
	"github.com/tokuhirom/ashron/internal/config"
)

const (
	// recentMessagesToKeep is the number of recent messages preserved verbatim
	// after compaction (kept alongside the LLM-generated summary).
	recentMessagesToKeep = 20

	// toolOutputTruncateLen is the maximum bytes kept for tool result content
	// in messages that fall outside the recent window during pruning.
	toolOutputTruncateLen = 200

	// prunedMarker ends every tool result shortened by Prune.
	prunedMarker = "\n[truncated]"

	// imageTokens is a rough estimate of what one image costs.
	imageTokens = 1000

	// pruneRatio is the fraction of MaxTokens at which lightweight pruning
	// (tool output truncation) kicks in. This is the first line of defense.
	pruneRatio = 0.80

	// summarizeRatio is the fraction of MaxTokens at which full LLM-based
	// summarization is triggered. This is the last resort.
	summarizeRatio = 0.90
)

// Manager handles context management and compaction
type Manager struct {
	config *config.ContextConfig

	// toolTokens is the size of the tool definitions sent with every request.
	toolTokens atomic.Int64
}

// NewManager creates a new context manager
func NewManager(cfg *config.ContextConfig) *Manager {
	return &Manager{
		config: cfg,
	}
}

// Clone returns a manager with the same settings for another conversation.
func (m *Manager) Clone() *Manager { return NewManager(m.config) }

// SetTools records the tool definitions that accompany every request. MCP
// servers in particular can take up a noticeable part of the context window.
func (m *Manager) SetTools(defs []api.Tool) {
	raw, err := json.Marshal(defs)
	if err != nil {
		return
	}
	// Compaction cannot shrink the definitions. The cap leaves it room to get
	// below its own threshold, so that it does not run on every turn.
	m.toolTokens.Store(int64(min(len(raw)/4, m.config.MaxTokens/2)))
}

// requestUsage estimates the size of a request with messages.
func (m *Manager) requestUsage(messages []api.Message) int {
	return m.GetTokenUsage(messages) + int(m.toolTokens.Load())
}

// GetTokenUsage estimates the token usage of messages: ~4 characters per token
// for ASCII, and one token per character for everything else, since scripts such
// as Japanese are far denser.
func (m *Manager) GetTokenUsage(messages []api.Message) int {
	ascii, other := 0, 0
	count := func(s string) {
		for _, r := range s {
			if r < 0x80 {
				ascii++
			} else {
				other++
			}
		}
	}
	for _, msg := range messages {
		count(msg.Content)
		count(msg.ReasoningContent)
		other += imageTokens * len(msg.Images)
		for _, tc := range msg.ToolCalls {
			count(tc.Function.Name)
			count(tc.Function.Arguments)
		}
	}
	return ascii/4 + other
}

// summarizeThreshold returns the usage ratio at which summarization is needed.
// A CompactionRatio below the built-in limit takes precedence.
func (m *Manager) summarizeThreshold() float32 {
	if m.config.CompactionRatio > 0 && m.config.CompactionRatio < summarizeRatio {
		return m.config.CompactionRatio
	}
	return summarizeRatio
}

// CompactionStatus returns the current estimated token usage, the summarization
// threshold, and whether auto-compact is enabled.
func (m *Manager) CompactionStatus(messages []api.Message) (current, threshold int, autoCompact bool) {
	current = m.requestUsage(messages)
	// Report the summarization threshold (the point of full compaction).
	threshold = int(m.summarizeThreshold() * float32(m.config.MaxTokens))
	autoCompact = m.config.AutoCompact
	return
}

// CompactionLevel indicates which stage of context management is needed.
type CompactionLevel int

const (
	// CompactionNone means no action needed.
	CompactionNone CompactionLevel = iota
	// CompactionPrune means lightweight pruning (tool output truncation) is needed.
	CompactionPrune
	// CompactionSummarize means full LLM summarization is needed.
	CompactionSummarize
)

// NeedsCompaction reports whether the context should be compacted.
// Kept for backward compatibility — returns true when any compaction is needed.
func (m *Manager) NeedsCompaction(messages []api.Message) bool {
	return m.CompactionLevel(messages) >= CompactionSummarize
}

// CompactionLevel returns the recommended compaction stage for the current context.
func (m *Manager) CompactionLevel(messages []api.Message) CompactionLevel {
	if !m.config.AutoCompact {
		return CompactionNone
	}
	usage := m.requestUsage(messages)
	maxTokens := m.config.MaxTokens

	// Message count overflow triggers full summarization.
	if m.config.MaxMessages > 0 && len(messages) > m.config.MaxMessages {
		return CompactionSummarize
	}

	// Pruning always kicks in somewhat before summarization, because it is free
	// and often makes summarization unnecessary.
	sumThreshold := m.summarizeThreshold()
	pruneThreshold := sumThreshold * (pruneRatio / summarizeRatio)

	if usage > int(sumThreshold*float32(maxTokens)) {
		return CompactionSummarize
	}
	if usage > int(pruneThreshold*float32(maxTokens)) {
		return CompactionPrune
	}
	return CompactionNone
}

// Prune reduces token usage by truncating large tool outputs in messages
// outside the recent window without removing messages or breaking message
// pairing. This is a cheap pre-step before LLM-based summarization.
func (m *Manager) Prune(messages []api.Message) []api.Message {
	if len(messages) <= recentMessagesToKeep {
		return messages
	}
	cutoff := len(messages) - recentMessagesToKeep
	result := make([]api.Message, len(messages))
	copy(result, messages)
	for i := 0; i < cutoff; i++ {
		for _, img := range result[i].Images {
			result[i].Content += fmt.Sprintf("\n[image %s dropped to save space]", img.Name)
		}
		result[i].Images = nil
		if result[i].Role == "tool" && len(result[i].Content) > toolOutputTruncateLen && !strings.HasSuffix(result[i].Content, prunedMarker) {
			result[i].Content = strings.ToValidUTF8(result[i].Content[:toolOutputTruncateLen], "") +
				fmt.Sprintf("\n[old output dropped; call get_tool_result with id=%q if you need it again]", result[i].ToolCallID) +
				prunedMarker
		}
	}
	return result
}

// BuildCompacted assembles a new message list from an LLM-generated summary
// and the most recent messages. Initial system messages are always kept.
// If scratchpad is non-empty, it is injected as a system message after the
// summary so the agent retains its notes across compaction.
func (m *Manager) BuildCompacted(summary string, original []api.Message, scratchpad string) []api.Message {
	var result []api.Message

	// Keep leading system messages (instructions, context, etc.)
	i := 0
	for i < len(original) && original[i].Role == "system" {
		result = append(result, original[i])
		i++
	}

	// Insert the LLM-generated summary as a system message.
	result = append(result, api.NewSystemMessage(
		"The following is a summary of the conversation so far:\n\n"+summary,
	))

	// Inject scratchpad notes so they survive compaction.
	if scratchpad != "" {
		result = append(result, api.NewSystemMessage(
			"The following are your scratchpad notes (written via scratchpad_write):\n\n"+scratchpad,
		))
	}

	// Append the most recent messages verbatim.
	rest := original[i:]
	recent := safeRecentMessages(rest, recentMessagesToKeep, m.config.MaxTokens/4, m.GetTokenUsage)

	// During a long tool loop the user's request can be far behind the recent
	// window. It must never be lost: it is what the agent is working on.
	if !hasUserMessage(recent) {
		for j := len(rest) - 1; j >= 0; j-- {
			if rest[j].Role == "user" {
				result = append(result, rest[j])
				break
			}
		}
	}
	return append(result, recent...)
}

func hasUserMessage(messages []api.Message) bool {
	for _, m := range messages {
		if m.Role == "user" {
			return true
		}
	}
	return false
}

// safeRecentMessages returns up to n recent messages that together stay within
// maxTokens. The result never starts with a tool result, so tool calls and
// their results are not split.
func safeRecentMessages(messages []api.Message, n, maxTokens int, tokens func([]api.Message) int) []api.Message {
	start := max(len(messages)-n, 0)
	for start < len(messages) && (messages[start].Role == "tool" || (maxTokens > 0 && tokens(messages[start:]) > maxTokens)) {
		start++
	}
	return messages[start:]
}

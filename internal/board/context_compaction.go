package board

import (
	"github.com/texhik/conclave/internal/domain"
)

// compactCheckpointHistory keeps a resumed attempt inside the model context
// window. It preserves the original request and the newest messages, drops the
// middle of a long retry transcript, and clips oversized tool output.
func compactCheckpointHistory(msgs []domain.Message, contextTokens int) []domain.Message {
	if len(msgs) <= 3 {
		return msgs
	}
	if contextTokens <= 0 {
		contextTokens = 131072
	}
	maxChars := contextTokens * 3 * 40 / 100
	if historyChars(msgs) <= maxChars {
		return msgs
	}
	first := clipHistoryMessage(msgs[0], 12000)
	note := domain.Message{
		Role: domain.RoleUser,
		Content: "[Earlier attempt transcript was compacted to fit the model context. " +
			"The worktree still contains your progress; inspect git status/diff if needed and continue from the most recent messages below.]",
	}
	headBudget := msgHistoryChars(first) + msgHistoryChars(note) + 64
	budget := maxChars - headBudget
	if budget < 2000 {
		budget = 2000
	}
	used := 0
	start := len(msgs)
	for i := len(msgs) - 1; i >= 1; i-- {
		clipped := clipHistoryMessage(msgs[i], 12000)
		c := msgHistoryChars(clipped)
		if used+c > budget && used > 0 {
			break
		}
		used += c
		start = i
	}
	// A tool result is only valid after its assistant tool call. Move the
	// boundary forward past dangling tool results.
	for start < len(msgs) && msgs[start].Role == domain.RoleTool {
		start++
	}
	if start >= len(msgs) {
		// Keep the last assistant/user message even if the suffix was a lone tool result.
		for i := len(msgs) - 1; i >= 1; i-- {
			if msgs[i].Role == domain.RoleAssistant || msgs[i].Role == domain.RoleUser {
				start = i
				break
			}
		}
	}
	if start <= 0 {
		start = 1
	}
	out := make([]domain.Message, 0, 2+len(msgs)-start)
	out = append(out, first, note)
	for _, m := range msgs[start:] {
		out = append(out, clipHistoryMessage(m, 12000))
	}
	// If the kept prefix is a tool message (should be rare), drop orphan tool
	// messages instead of sending them without their assistant call.
	for len(out) > 2 && out[2].Role == domain.RoleTool {
		out = append(out[:2], out[3:]...)
	}
	return out
}

func clipHistoryMessage(m domain.Message, max int) domain.Message {
	m.Content = clipHistory(m.Content, max)
	m.Reasoning = clipHistory(m.Reasoning, max/2)
	if len(m.ToolCalls) > 0 {
		calls := append([]domain.ToolCall(nil), m.ToolCalls...)
		for i := range calls {
			// Tool-call arguments must remain valid JSON; replace huge payloads
			// with a tiny valid object instead of slicing them mid-string.
			if len(calls[i].Arguments) > 4000 {
				calls[i].Arguments = `{"_compacted":true}`
			}
		}
		m.ToolCalls = calls
	}
	return m
}

func clipHistory(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n...[compacted]"
}

func msgHistoryChars(m domain.Message) int {
	n := len(m.Content) + len(m.Reasoning) + len(m.Name)
	for _, tc := range m.ToolCalls {
		n += len(tc.Name) + len(tc.Arguments) + len(tc.ID)
	}
	return n
}

func historyChars(msgs []domain.Message) int {
	n := 0
	for _, m := range msgs {
		n += msgHistoryChars(m)
	}
	return n
}

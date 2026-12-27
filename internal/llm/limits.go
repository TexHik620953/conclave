package llm

import "fmt"

// outputLimit bounds a single completion for both Responses and Chat Completions.
// A provider may advertise its entire context as the output limit; reserving
// that much would leave no room for a prompt. Treat it as an unspecified limit
// unless the caller supplied a smaller, usable budget.
func (m Model) outputLimit(requested, input int) (int, error) {
	limit := m.MaxOutput
	if requested > 0 && (limit <= 0 || requested < limit) {
		limit = requested
	}
	if limit <= 0 || (m.Context > 0 && limit >= m.Context) {
		limit = 8192
	}
	if m.Context <= 0 {
		return limit, nil
	}
	// Input is estimated, so keep a margin for tokenizer differences.
	remaining := m.Context - input - 512
	if remaining < 512 {
		return 0, fmt.Errorf("context window exceeded: estimated input %d leaves no room for output in %d tokens; compact the conversation", input, m.Context)
	}
	return min(limit, remaining), nil
}

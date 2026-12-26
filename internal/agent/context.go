package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
)

func isContextRebuildable(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	for _, needle := range []string{
		"context window exceeded", "context length", "context_length_exceeded",
		"maximum context", "prompt is too long", "too many tokens", "invalid history",
	} {
		if strings.Contains(text, needle) {
			return true
		}
	}
	return false
}

// worktreeDigest is a compact fingerprint of tracked and untracked working
// tree changes, used only to decide whether a tool step made progress.
func worktreeDigest(ctx context.Context, cwd string) string {
	if strings.TrimSpace(cwd) == "" {
		return ""
	}
	// Avoid spawning Git for plain temporary directories and unit tests.
	if _, err := os.Stat(filepath.Join(cwd, ".git")); err != nil {
		return ""
	}
	cmd := exec.CommandContext(ctx, "git", "-C", cwd, "status", "--porcelain", "--untracked-files=all")
	status, err := cmd.Output()
	if err != nil {
		return ""
	}
	diff := exec.CommandContext(ctx, "git", "-C", cwd, "diff", "--no-color", "--", ".")
	diffOut, _ := diff.Output()
	h := sha256.New()
	h.Write(status)
	h.Write([]byte{0})
	h.Write(diffOut)
	return hex.EncodeToString(h.Sum(nil)[:8])
}

var ErrContextBudget = errors.New("context budget exceeded before model request")

type ContextStats struct {
	EstimatedTokens int
	HighTokens      int
	LowTokens       int
	Compacted       bool
	OmittedGroups   int
}

type messageGroup struct {
	messages []domain.Message
}

// prepareRequestMessages validates message groups and fits the request into
// the model context before every Stream call. The stable system + goal prefix
// is preserved, whole assistant/tool groups are kept or collapsed together,
// and missing/duplicate tool results are repaired without re-executing tools.
func prepareRequestMessages(msgs []domain.Message, tools []llm.Tool, model llm.Model, lastPrompt, lastEstimate int, forceLow bool) ([]domain.Message, ContextStats, error) {
	ctxTokens := model.Context
	if ctxTokens <= 0 {
		ctxTokens = 131072
	}
	reserve := model.MaxOutput
	if reserve <= 0 {
		reserve = 8192
	}
	if reserve > ctxTokens/3 {
		reserve = ctxTokens / 3
	}
	available := ctxTokens - reserve - ctxTokens/10
	if available < 128 {
		return nil, ContextStats{}, fmt.Errorf("%w: model context %d leaves no input room after output reserve %d", ErrContextBudget, ctxTokens, reserve)
	}
	high := available * 75 / 100
	low := available * 50 / 100
	if high < 64 {
		high = available
	}
	if low < 32 {
		low = available / 2
	}
	if forceLow {
		high = low
	}
	stats := ContextStats{HighTokens: high, LowTokens: low}

	cleaned := sanitizeMessages(msgs)
	system, groups := normalizeGroups(cleaned)
	trimmed := append([]domain.Message(nil), system...)
	for _, group := range groups {
		trimmed = append(trimmed, group.messages...)
	}
	if stats.EstimatedTokens = calibratedEstimate(trimmed, tools, lastPrompt, lastEstimate); stats.EstimatedTokens <= high && !forceLow {
		return trimmed, stats, nil
	}

	mandatory := append([]domain.Message(nil), system...)
	start := 0
	if len(groups) > 0 && groups[0].isGoal() {
		goalBudget := available / 5
		if goalBudget < 256 {
			goalBudget = 256
		}
		if goalBudget > low/2 {
			goalBudget = low / 2
		}
		goal := clipMessage(groups[0].messages[0], maxCharsForTokens(goalBudget))
		mandatory = append(mandatory, goal)
		start = 1
	}
	if len(mandatory) == 0 {
		return nil, stats, fmt.Errorf("%w: request has no system or user goal", ErrContextBudget)
	}
	mandatoryEst := calibratedEstimate(mandatory, tools, lastPrompt, lastEstimate)
	if len(system) > 0 && estimatedTokens(system, tools, lastPrompt, lastEstimate) > available {
		return nil, stats, fmt.Errorf("%w: system prompt needs about %d tokens but only %d are available", ErrContextBudget, estimatedTokens(system, tools, lastPrompt, lastEstimate), available)
	}
	if mandatoryEst > available {
		// Goal clipping above should normally prevent this; report instead of
		// sending an unprepared request.
		return nil, stats, fmt.Errorf("%w: mandatory system and goal need about %d tokens but only %d are available", ErrContextBudget, mandatoryEst, available)
	}

	budget := low - mandatoryEst
	if budget < 64 {
		budget = 64
	}
	// Reserve room for the structured summary note so the final request lands
	// near the lower threshold, not just below the hard window limit.
	if budget > 512 {
		budget -= 192
	}
	var tail []domain.Message
	used := 0
	cut := len(groups)
	for i := len(groups) - 1; i >= start; i-- {
		cost := calibratedEstimate(groups[i].messages, tools, lastPrompt, lastEstimate)
		if used+cost > budget {
			break
		}
		tail = append(append([]domain.Message(nil), groups[i].messages...), tail...)
		used += cost
		cut = i
	}
	// Keep a compact representation of the newest group if even it did not fit.
	if len(tail) == 0 && cut > start {
		newest := groups[len(groups)-1]
		if compact, ok := compactGroup(newest, maxCharsForTokens(max(256, budget))); ok {
			tail = compact
			cut = len(groups) - 1
		}
	}
	omitted := cut - start
	summaryText := summarizeGroups(groups[start:cut])
	summaryChars := maxCharsForTokens(max(64, budget-used))
	if summaryText != "" {
		summary := domain.Message{Role: domain.RoleUser, Content: "[Context compacted before request; full transcript stays in the local checkpoint]\n" + clipText(summaryText, summaryChars)}
		// Aim for the lower compaction threshold; shrink the summary before
		// letting the request approach the hard available-input limit.
		target := low
		if target < mandatoryEst+64 {
			target = available
		}
		for len(summary.Content) > 80 {
			cand := append(append(append([]domain.Message(nil), mandatory...), summary), tail...)
			if calibratedEstimate(cand, tools, lastPrompt, lastEstimate) <= target {
				break
			}
			summary.Content = clipText(summary.Content, len(summary.Content)*2/3)
		}
		tail = append([]domain.Message{summary}, tail...)
	}
	out := append(append([]domain.Message(nil), mandatory...), tail...)
	out = append([]domain.Message(nil), out...)
	// Final structural check: never let two consecutive compound groups or
	// dangling tool metadata leave the runtime unprepared.
	out = validatePrepared(out)
	stats.Compacted = true
	stats.OmittedGroups = omitted
	stats.EstimatedTokens = calibratedEstimate(out, tools, lastPrompt, lastEstimate)
	if stats.EstimatedTokens > available {
		return nil, stats, fmt.Errorf("%w: compacted request still needs about %d tokens but only %d are available", ErrContextBudget, stats.EstimatedTokens, available)
	}
	return out, stats, nil
}

func estimatedTokens(msgs []domain.Message, tools []llm.Tool, lastPrompt, lastEstimate int) int {
	chars := 0
	for _, m := range msgs {
		chars += len(m.Content) + len(m.Reasoning) + len(m.Name) + len(m.ToolCallID)
		for _, tc := range m.ToolCalls {
			chars += len(tc.Name) + len(tc.Arguments) + len(tc.ID)
		}
	}
	if len(tools) > 0 {
		if b, err := json.Marshal(tools); err == nil {
			chars += len(b)
		}
	}
	// Conservative estimate for mixed English/Russian/code content.
	est := chars/3 + len(msgs)*4 + 32
	return est
}

func calibratedEstimate(msgs []domain.Message, tools []llm.Tool, lastPrompt, lastEstimate int) int {
	est := estimatedTokens(msgs, tools, lastPrompt, lastEstimate)
	if lastPrompt > 0 && lastEstimate > 0 {
		ratio := float64(lastPrompt) / float64(lastEstimate)
		if ratio < 0.5 {
			ratio = 0.5
		}
		if ratio > 2.5 {
			ratio = 2.5
		}
		est = int(float64(est) * ratio)
	}
	return est
}

func maxCharsForTokens(tokens int) int {
	if tokens < 64 {
		tokens = 64
	}
	return tokens * 3
}

func sanitizeMessages(msgs []domain.Message) []domain.Message {
	out := make([]domain.Message, 0, len(msgs))
	for _, m := range msgs {
		m.Content = validUTF8(m.Content)
		m.Reasoning = validUTF8(m.Reasoning)
		m.Name = validUTF8(m.Name)
		if len(m.ToolCalls) > 0 {
			calls := make([]domain.ToolCall, len(m.ToolCalls))
			for i, tc := range m.ToolCalls {
				tc.Name = validUTF8(tc.Name)
				tc.Arguments = validUTF8(tc.Arguments)
				if !json.Valid([]byte(tc.Arguments)) {
					tc.Arguments = `{"_compacted":true,"_invalid_json":true}`
				}
				calls[i] = tc
			}
			m.ToolCalls = calls
		}
		out = append(out, m)
	}
	return out
}

func validUTF8(s string) string {
	if utf8.ValidString(s) {
		return s
	}
	return strings.ToValidUTF8(s, "\uFFFD")
}

func normalizeGroups(msgs []domain.Message) ([]domain.Message, []messageGroup) {
	var system []domain.Message
	var groups []messageGroup
	for i := 0; i < len(msgs); {
		m := msgs[i]
		if m.Role == domain.RoleSystem {
			system = append(system, m)
			i++
			continue
		}
		if m.Role == domain.RoleTool {
			// Orphan tool result: drop it instead of sending invalid history.
			i++
			continue
		}
		if m.Role == domain.RoleAssistant && len(m.ToolCalls) > 0 {
			calls := m.ToolCalls
			callIDs := map[string]domain.ToolCall{}
			order := make([]string, 0, len(calls))
			seenCalls := map[string]bool{}
			var cleanCalls []domain.ToolCall
			for _, tc := range calls {
				if tc.ID == "" || seenCalls[tc.ID] {
					continue
				}
				seenCalls[tc.ID] = true
				callIDs[tc.ID] = tc
				order = append(order, tc.ID)
				cleanCalls = append(cleanCalls, tc)
			}
			m.ToolCalls = cleanCalls
			j := i + 1
			results := map[string]domain.Message{}
			duplicates := 0
			for j < len(msgs) && msgs[j].Role == domain.RoleTool {
				res := msgs[j]
				if _, ok := callIDs[res.ToolCallID]; ok {
					if _, dup := results[res.ToolCallID]; dup {
						duplicates++
					} else {
						results[res.ToolCallID] = res
					}
				}
				j++
			}
			group := []domain.Message{m}
			for _, id := range order {
				if res, ok := results[id]; ok {
					group = append(group, res)
				} else {
					tc := callIDs[id]
					group = append(group, domain.Message{
						ID: "repaired_" + id, Role: domain.RoleTool, ToolCallID: id, Name: tc.Name,
						Content: "ERROR: tool call has no recorded result (interrupted or incomplete history). Do not repeat already executed work; inspect the current state before continuing.",
					})
				}
			}
			_ = duplicates
			groups = append(groups, messageGroup{messages: group})
			i = j
			continue
		}
		groups = append(groups, messageGroup{messages: []domain.Message{m}})
		i++
	}
	return system, groups
}

func (g messageGroup) isGoal() bool {
	for _, m := range g.messages {
		if m.Role == domain.RoleUser {
			return true
		}
	}
	return false
}

func compactGroup(g messageGroup, maxChars int) ([]domain.Message, bool) {
	if maxChars < 80 {
		return nil, false
	}
	var out []domain.Message
	for _, m := range g.messages {
		cm := clipMessage(m, maxChars)
		if len(cm.ToolCalls) > 0 {
			// Collapse a giant tool-call group into one factual note.
			names := make([]string, 0, len(cm.ToolCalls))
			for _, tc := range cm.ToolCalls {
				names = append(names, tc.Name)
			}
			return []domain.Message{{
				ID: m.ID, Role: domain.RoleUser,
				Content: clipText("[Compacted tool call group omitted: "+strings.Join(names, ", ")+"]", maxChars),
			}}, true
		}
		out = append(out, cm)
	}
	return out, len(out) > 0
}

func summarizeGroups(groups []messageGroup) string {
	if len(groups) == 0 {
		return ""
	}
	toolCounts := map[string]int{}
	toolErrors := 0
	changed := map[string]bool{}
	lastResult := ""
	lastAssistant := ""
	for _, g := range groups {
		for _, m := range g.messages {
			if m.Role == domain.RoleAssistant && len(m.ToolCalls) > 0 {
				for _, tc := range m.ToolCalls {
					toolCounts[tc.Name]++
					if p := toolPath(tc); p != "" {
						changed[p] = true
					}
				}
				if strings.TrimSpace(m.Content) != "" {
					lastAssistant = firstLine(m.Content)
				}
			}
			if m.Role == domain.RoleTool {
				if strings.HasPrefix(strings.TrimSpace(m.Content), "ERROR:") {
					toolErrors++
				}
				if strings.TrimSpace(m.Content) != "" {
					lastResult = firstLine(m.Content)
				}
			}
			if m.Role == domain.RoleUser && len(g.messages) == 1 {
				lastResult = firstLine(m.Content)
			}
		}
	}
	names := make([]string, 0, len(toolCounts))
	for name := range toolCounts {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		parts = append(parts, fmt.Sprintf("%s x%d", name, toolCounts[name]))
	}
	paths := make([]string, 0, len(changed))
	for p := range changed {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var b strings.Builder
	fmt.Fprintf(&b, "Compacted %d earlier message group(s).", len(groups))
	if len(parts) > 0 {
		fmt.Fprintf(&b, " Tools: %s; tool errors: %d.", strings.Join(parts, ", "), toolErrors)
	}
	if len(paths) > 0 {
		fmt.Fprintf(&b, " Changed paths: %s.", strings.Join(paths, ", "))
	}
	if lastAssistant != "" {
		fmt.Fprintf(&b, " Earlier summary: %s", clipText(lastAssistant, 240))
	}
	if lastResult != "" {
		fmt.Fprintf(&b, " Last observation: %s", clipText(lastResult, 240))
	}
	return validUTF8(b.String())
}

func toolPath(tc domain.ToolCall) string {
	var in struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(tc.Arguments), &in) != nil {
		return ""
	}
	return strings.TrimSpace(in.Path)
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return strings.TrimSpace(s[:i])
	}
	return s
}

func validatePrepared(msgs []domain.Message) []domain.Message {
	// Remove duplicate/orphaned records and ensure every tool call still has a
	// matching response. Re-normalization also validates repaired JSON.
	_, groups := normalizeGroups(sanitizeMessages(msgs))
	out := make([]domain.Message, 0, len(msgs))
	for _, m := range msgs {
		if m.Role == domain.RoleSystem {
			out = append(out, m)
			break
		}
	}
	for _, g := range groups {
		out = append(out, g.messages...)
	}
	return out
}

func clipMessage(m domain.Message, maxChars int) domain.Message {
	if maxChars < 64 {
		maxChars = 64
	}
	m.Content = clipUTF8(m.Content, maxChars)
	m.Reasoning = clipUTF8(m.Reasoning, maxChars/2)
	if len(m.ToolCalls) > 0 {
		calls := make([]domain.ToolCall, len(m.ToolCalls))
		for i, tc := range m.ToolCalls {
			if !json.Valid([]byte(tc.Arguments)) {
				tc.Arguments = `{"_compacted":true,"_invalid_json":true}`
			} else if len(tc.Arguments) > maxChars/3 {
				tc.Arguments = `{"_compacted":true}`
			}
			calls[i] = tc
		}
		m.ToolCalls = calls
	}
	return m
}

func clipText(s string, maxChars int) string {
	if maxChars < 16 {
		maxChars = 16
	}
	return clipUTF8(s, maxChars)
}

func clipUTF8(s string, max int) string {
	if max < 8 {
		max = 8
	}
	if len(s) <= max {
		return validUTF8(s)
	}
	head := max * 3 / 4
	tail := max - head
	// Avoid splitting a UTF-8 rune at the cut points.
	for head > 0 && !utf8.RuneStart(s[head]) {
		head--
	}
	start := len(s) - tail
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return validUTF8(s[:head] + "\n...[compacted]...\n" + s[start:])
}

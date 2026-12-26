package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/tools"
)

type Config struct {
	AgentID              string
	SessionID            string
	RunID                string
	AttemptID            string
	Pool                 string
	ProfileName          string
	ProfileVersion       string
	RetryReason          string
	TaskID               string
	Model                llm.Model
	Client               llm.Client
	System               string
	Effort               string
	Temperature          float64
	DisableContextBudget bool
	MaxSteps             int
	Cwd                  string
	Mode                 domain.Mode
	Permissions          tools.Env
	Tools                *tools.Registry
	Events               *event.Bus
	OnEvent              func(domain.Event)
	OnMessage            func(domain.Message)
	AfterTools           func([]domain.Message) error
	StopAfterTools       func([]domain.Message) bool
}

type Result struct {
	Messages         []domain.Message
	Usage            domain.Usage
	Records          []domain.UsageRecord
	Spans            []domain.MetricSpan
	LastPromptTokens int
}

// ScopeBlockedError means the agent repeatedly tried to modify files outside
// its write_scope or read-only role and stopped early. Retrying the same task
// with the same scope cannot fix it.
type ScopeBlockedError struct {
	Count int
	Last  string
}

func (e *ScopeBlockedError) Error() string {
	return fmt.Sprintf("agent stopped after %d write_scope/read-only violations: %s", e.Count, e.Last)
}

type Runtime struct {
	cfg            Config
	editMismatches map[string]int
}

func New(cfg Config) *Runtime {
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 120
	}
	if cfg.AgentID == "" {
		cfg.AgentID = domain.NewID("agent")
	}
	return &Runtime{cfg: cfg}
}

func (r *Runtime) AgentID() string { return r.cfg.AgentID }

func (r *Runtime) Run(ctx context.Context, history []domain.Message) (Result, error) {
	msgs := make([]domain.Message, 0, len(history)+4)
	if r.cfg.System != "" {
		msgs = append(msgs, domain.Message{Role: domain.RoleSystem, Content: r.cfg.System, CreatedAt: time.Now()})
	}
	msgs = append(msgs, history...)
	var total domain.Usage
	var added []domain.Message
	var records []domain.UsageRecord
	var spans []domain.MetricSpan
	lastPrompt := 0
	seenCalls := map[string]int{}
	warnedSteps := false
	emptyRetries := 0
	noProgressSteps := 0
	scopeErrors := 0
	contextRebuilds := 0
	lastEstimate := 0
	seenEvidence := map[string]bool{}
	r.editMismatches = map[string]int{}
	lastTree := worktreeDigest(ctx, r.cfg.Cwd)

	r.publish("agent.started", "", map[string]any{"agent_id": r.cfg.AgentID, "model": r.cfg.Model.Ref, "task_id": r.cfg.TaskID})
	defer func() {
		r.publish("agent.finished", "", map[string]any{"agent_id": r.cfg.AgentID, "usage": total})
	}()

	reqTools := r.cfg.Tools.Specs()
	for step := 0; step < r.cfg.MaxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return Result{Messages: added, Usage: total, Records: records, Spans: spans, LastPromptTokens: lastPrompt}, err
		}
		if !warnedSteps && r.cfg.MaxSteps > 3 && step >= r.cfg.MaxSteps-3 {
			warnedSteps = true
			msgs = append(msgs, domain.Message{
				ID: domain.NewID("msg"), Role: domain.RoleUser, CreatedAt: time.Now(),
				Content: fmt.Sprintf("Only %d model steps remain in this attempt. Stop calling tools now and give your final report using the work already done. If work is blocked or incomplete, state the exact blocker and remaining steps clearly.", r.cfg.MaxSteps-step),
			})
		}
		var content, reasoning strings.Builder
		var calls []domain.ToolCall
		var stepUsage domain.Usage
		requestID := domain.NewID("req")
		stepStarted := time.Now()
		var firstTokenAt time.Time
		retryReason := r.cfg.RetryReason
		r.publish("assistant.started", "", map[string]any{"agent_id": r.cfg.AgentID, "step": step, "request_id": requestID})
		var err error
		for attempt := 0; attempt < 2; attempt++ {
			content.Reset()
			reasoning.Reset()
			calls = nil
			stepUsage = domain.Usage{}
			firstTokenAt = time.Time{}
			var prepared []domain.Message
			var stats ContextStats
			var prepErr error
			if r.cfg.DisableContextBudget {
				prepared = sanitizeMessages(msgs)
				stats.EstimatedTokens = calibratedEstimate(prepared, reqTools, lastPrompt, lastEstimate)
			} else {
				prepared, stats, prepErr = prepareRequestMessages(msgs, reqTools, r.cfg.Model, lastPrompt, lastEstimate, attempt > 0)
			}
			if prepErr != nil {
				err = prepErr
				break
			}
			lastEstimate = stats.EstimatedTokens
			if stats.Compacted {
				r.publish("context.compacted", "", map[string]any{
					"agent_id": r.cfg.AgentID, "step": step, "omitted_groups": stats.OmittedGroups,
					"estimated_tokens": stats.EstimatedTokens, "low_tokens": stats.LowTokens,
				})
			}
			err = r.cfg.Client.Stream(ctx, r.cfg.Model, llm.Request{
				Messages:    prepared,
				Tools:       reqTools,
				Effort:      r.cfg.Effort,
				Temperature: r.cfg.Temperature,
			}, func(e llm.Event) error {
				if firstTokenAt.IsZero() && (e.Type == llm.EventText || e.Type == llm.EventReason || e.Type == llm.EventTool) {
					firstTokenAt = time.Now()
				}
				switch e.Type {
				case llm.EventText:
					content.WriteString(e.Text)
					r.publish("assistant.delta", e.Text, map[string]any{"agent_id": r.cfg.AgentID, "step": step})
				case llm.EventReason:
					reasoning.WriteString(e.Text)
					r.publish("assistant.reasoning", e.Text, map[string]any{"agent_id": r.cfg.AgentID, "step": step})
				case llm.EventTool:
					calls = append(calls, e.ToolCall)
				case llm.EventUsage:
					stepUsage.Add(e.Usage)
					if e.Usage.PromptTokens > 0 {
						lastPrompt = e.Usage.PromptTokens
					}
				}
				return nil
			})
			if err != nil && attempt == 0 && contextRebuilds == 0 && isContextRebuildable(err) && ctx.Err() == nil {
				contextRebuilds++
				retryReason = "context_rebuild"
				r.publish("context.rebuild", err.Error(), map[string]any{"agent_id": r.cfg.AgentID, "step": step})
				continue
			}
			if err != nil && attempt > 0 && isContextRebuildable(err) {
				err = fmt.Errorf("context rebuild failed after one corrected request: %w", err)
			}
			break
		}
		total.Add(stepUsage)
		outcome := "ok"
		if err != nil {
			outcome = "error"
			if errors.Is(err, context.Canceled) {
				outcome = "cancelled"
			}
		}
		firstMS := int64(0)
		if !firstTokenAt.IsZero() {
			firstMS = firstTokenAt.Sub(stepStarted).Milliseconds()
		}
		parentStep := 0
		if step > 0 {
			parentStep = step - 1
		}
		rec := domain.UsageRecord{
			RunID: r.cfg.RunID, Pool: r.cfg.Pool, AttemptID: r.cfg.AttemptID,
			Provider: r.cfg.Model.Provider, Model: r.cfg.Model.ID,
			AgentID: r.cfg.AgentID, TaskID: r.cfg.TaskID,
			Step: step, RequestID: requestID, Effort: r.cfg.Effort,
			Profile: r.cfg.ProfileName, ProfileVersion: r.cfg.ProfileVersion,
			StartedAt: stepStarted, DurationMS: time.Since(stepStarted).Milliseconds(), FirstTokenMS: firstMS,
			Outcome: outcome, RetryReason: retryReason, ParentStep: parentStep,
			TransportRetries: stepUsage.TransportRetries,
			InputTokens:      stepUsage.PromptTokens, OutputTokens: stepUsage.CompletionTokens,
			CachedTokens: stepUsage.CachedTokens, ReasoningTokens: stepUsage.ReasoningTokens,
			Requests: stepUsage.Requests, LastContext: lastPrompt,
			ContextWindow: r.cfg.Model.Context,
		}
		records = append(records, rec)
		r.publish("usage.updated", "", rec)
		if err != nil {
			if content.Len() > 0 || reasoning.Len() > 0 {
				partial := domain.Message{ID: domain.NewID("msg"), Role: domain.RoleAssistant, Content: content.String(), Reasoning: reasoning.String(), Interrupted: true, CreatedAt: time.Now()}
				added = append(added, partial)
				if r.cfg.OnMessage != nil {
					r.cfg.OnMessage(partial)
				}
				r.publish("assistant.completed", "", partial)
			}
			if errors.Is(err, context.Canceled) {
				r.publish("agent.cancelled", err.Error(), map[string]any{"agent_id": r.cfg.AgentID})
			} else {
				r.publish("agent.error", err.Error(), map[string]any{"agent_id": r.cfg.AgentID})
			}
			return Result{Messages: added, Usage: total, Records: records, Spans: spans, LastPromptTokens: lastPrompt}, err
		}
		assistant := domain.Message{
			ID: domain.NewID("msg"), Role: domain.RoleAssistant,
			Content: content.String(), Reasoning: reasoning.String(),
			ToolCalls: calls, CreatedAt: time.Now(),
		}
		if len(calls) == 0 && strings.TrimSpace(assistant.Content) == "" && strings.TrimSpace(assistant.Reasoning) == "" {
			if emptyRetries < 2 && step+1 < r.cfg.MaxSteps {
				emptyRetries++
				msgs = append(msgs, domain.Message{
					ID: domain.NewID("msg"), Role: domain.RoleUser, CreatedAt: time.Now(),
					Content: "Your previous response was empty. Continue the task now: call the required tool or provide your final answer.",
				})
				continue
			}
			err = fmt.Errorf("model returned an empty response")
			r.publish("agent.error", err.Error(), map[string]any{"agent_id": r.cfg.AgentID})
			return Result{Messages: added, Usage: total, Records: records, Spans: spans, LastPromptTokens: lastPrompt}, err
		}
		msgs = append(msgs, assistant)
		added = append(added, assistant)
		if r.cfg.OnMessage != nil {
			r.cfg.OnMessage(assistant)
		}
		r.publish("assistant.completed", "", assistant)
		if len(calls) == 0 {
			return Result{Messages: added, Usage: total, Records: records, Spans: spans, LastPromptTokens: lastPrompt}, nil
		}
		results := r.runToolBatch(ctx, calls, seenCalls, step, requestID)
		duplicates := 0
		madeProgress := false
		lastScopeError := ""
		for _, res := range results {
			if res.span.Kind != "" {
				spans = append(spans, res.span)
			}
			if res.duplicate {
				duplicates++
			}
			if res.err == nil && !res.duplicate {
				digest := res.call.Name + "\x00" + res.text
				if !seenEvidence[digest] {
					seenEvidence[digest] = true
					madeProgress = true
				}
			}
			var scopeErr *tools.ScopeError
			if errors.As(res.err, &scopeErr) {
				scopeErrors++
				lastScopeError = scopeErr.Error()
			}
			toolMsg := domain.Message{
				ID: domain.NewID("tool"), Role: domain.RoleTool,
				ToolCallID: res.call.ID, Name: res.call.Name, Content: res.text, CreatedAt: time.Now(),
			}
			if res.err != nil {
				toolMsg.Content = "ERROR: " + res.err.Error() + "\n" + res.text
				r.publish("tool.failed", res.err.Error(), map[string]any{"agent_id": r.cfg.AgentID, "name": res.call.Name, "call_id": res.call.ID, "batch_id": res.batchID})
			} else {
				r.publish("tool.completed", res.text, map[string]any{"agent_id": r.cfg.AgentID, "name": res.call.Name, "call_id": res.call.ID, "batch_id": res.batchID})
			}
			msgs = append(msgs, toolMsg)
			added = append(added, toolMsg)
			if r.cfg.OnMessage != nil {
				r.cfg.OnMessage(toolMsg)
			}
		}
		if duplicates > 0 {
			msgs = append(msgs, domain.Message{
				ID: domain.NewID("msg"), Role: domain.RoleUser, CreatedAt: time.Now(),
				Content: "One or more tool calls were skipped because they repeated an identical earlier call. Do not call them again. Use the existing results and either take the next distinct step or stop calling tools and write your final report now.",
			})
		}
		if r.cfg.AfterTools != nil {
			if err := r.cfg.AfterTools(added); err != nil {
				return Result{Messages: added, Usage: total, Records: records, Spans: spans, LastPromptTokens: lastPrompt}, err
			}
		}
		if r.cfg.StopAfterTools != nil && r.cfg.StopAfterTools(added) {
			return Result{Messages: added, Usage: total, Records: records, Spans: spans, LastPromptTokens: lastPrompt}, nil
		}
		if tree := worktreeDigest(ctx, r.cfg.Cwd); tree != "" && tree != lastTree {
			madeProgress = true
			lastTree = tree
		}
		if scopeErrors >= 3 {
			err := &ScopeBlockedError{Count: scopeErrors, Last: lastScopeError}
			r.publish("agent.error", err.Error(), map[string]any{"agent_id": r.cfg.AgentID})
			return Result{Messages: added, Usage: total, Records: records, Spans: spans, LastPromptTokens: lastPrompt}, err
		}
		if madeProgress {
			noProgressSteps = 0
		} else {
			noProgressSteps++
		}
		if noProgressSteps >= 3 {
			err := fmt.Errorf("agent made no progress for %d consecutive steps (repeated identical calls or failing tools)", noProgressSteps)
			r.publish("agent.error", err.Error(), map[string]any{"agent_id": r.cfg.AgentID})
			return Result{Messages: added, Usage: total, Records: records, Spans: spans, LastPromptTokens: lastPrompt}, err
		}
	}
	err := fmt.Errorf("agent exceeded maximum steps (%d)", r.cfg.MaxSteps)
	r.publish("agent.error", err.Error(), nil)
	return Result{Messages: added, Usage: total, Records: records, Spans: spans, LastPromptTokens: lastPrompt}, err
}

type toolOutcome struct {
	call      domain.ToolCall
	text      string
	err       error
	batchID   string
	duplicate bool
	span      domain.MetricSpan
}

func (r *Runtime) baseSpan(kind, name string) domain.MetricSpan {
	return domain.MetricSpan{
		Kind: kind, Name: name, SessionID: r.cfg.SessionID, RunID: r.cfg.RunID,
		Pool: r.cfg.Pool, TaskID: r.cfg.TaskID, AttemptID: r.cfg.AttemptID,
		AgentID: r.cfg.AgentID, Profile: r.cfg.ProfileName, ProfileVersion: r.cfg.ProfileVersion,
	}
}

func (r *Runtime) runToolBatch(ctx context.Context, calls []domain.ToolCall, seen map[string]int, step int, requestID string) []toolOutcome {
	out := make([]toolOutcome, len(calls))
	if len(calls) == 0 {
		return out
	}
	batchID := ""
	if len(calls) > 1 {
		batchID = domain.NewID("batch")
		r.publish("tools.batch.started", "", map[string]any{"agent_id": r.cfg.AgentID, "batch_id": batchID, "calls": calls})
	}
	duplicate := make([]bool, len(calls))
	for i, call := range calls {
		key := call.Name + "\x00" + strings.TrimSpace(call.Arguments)
		if seen[key] > 0 {
			duplicate[i] = true
			now := time.Now()
			span := r.baseSpan("tool", call.Name)
			span.ParentID = call.ID
			span.Step, span.RequestID = step, requestID
			span.StartedAt, span.EndedAt = now, now
			span.ResultType, span.Outcome = "duplicate", "skipped"
			out[i] = toolOutcome{
				call:      call,
				text:      "Duplicate tool call skipped: this exact call already executed earlier in this task. Do not repeat it; use the previous result and produce your final answer or take the next distinct step.",
				batchID:   batchID,
				duplicate: true,
				span:      span,
			}
		}
	}
	for i, call := range calls {
		if duplicate[i] {
			continue
		}
		key := call.Name + "\x00" + strings.TrimSpace(call.Arguments)
		seen[key]++
	}
	runOne := func(i int) {
		call := calls[i]
		r.publish("tool.started", "", map[string]any{"agent_id": r.cfg.AgentID, "call": call, "batch_id": batchID})
		text, err, span := r.runTool(ctx, call, step, requestID)
		var mismatch *tools.EditMismatchError
		if errors.As(err, &mismatch) {
			key := mismatch.Path + "\x00" + mismatch.Version
			r.editMismatches[key]++
			if r.editMismatches[key] >= 2 {
				err = fmt.Errorf("%w; edit_file failed %d times for file version %s without new content; do not retry the same old_string: call read_file for the hinted range or use write_file to replace the file", err, r.editMismatches[key], mismatch.Version)
			}
		}
		out[i] = toolOutcome{call: call, text: text, err: err, batchID: batchID, span: span}
	}
	runParallel := func(indexes []int) {
		if len(indexes) == 0 {
			return
		}
		sem := make(chan struct{}, 8)
		var wg sync.WaitGroup
		for _, i := range indexes {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				defer func() {
					if rec := recover(); rec != nil {
						out[i] = toolOutcome{call: calls[i], err: fmt.Errorf("tool %s panicked: %v", calls[i].Name, rec), batchID: batchID}
					}
				}()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					out[i] = toolOutcome{call: calls[i], err: ctx.Err(), batchID: batchID}
					return
				}
				runOne(i)
			}(i)
		}
		wg.Wait()
	}

	var parallel, serial []int
	for i, call := range calls {
		if duplicate[i] {
			continue
		}
		if parallelSafeCall(call) {
			parallel = append(parallel, i)
		} else {
			serial = append(serial, i)
		}
	}
	// Read-only calls can run together even when the same assistant turn also
	// contains a side-effecting call (for example a shell write).
	if len(parallel) > 1 {
		runParallel(parallel)
	} else {
		for _, i := range parallel {
			runOne(i)
		}
	}
	for _, i := range serial {
		runOne(i)
	}
	if batchID != "" {
		r.publish("tools.batch.completed", "", map[string]any{"agent_id": r.cfg.AgentID, "batch_id": batchID, "count": len(calls)})
	}
	return out
}

func parallelSafeCall(call domain.ToolCall) bool {
	switch call.Name {
	case "read_file", "list_dir", "glob", "grep", "git", "web_fetch", "web_search", "list_tasks", "list_workers":
		return true
	case "shell":
		return shellReadOnly(call.Arguments)
	default:
		return false
	}
}

func shellReadOnly(raw string) bool {
	var in struct {
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(raw), &in) != nil {
		return false
	}
	command := strings.TrimSpace(in.Command)
	if command == "" {
		return false
	}
	command = strings.ReplaceAll(command, "2>/dev/null", "")
	command = strings.ReplaceAll(command, "2>&1", "")
	if strings.Contains(command, ">") || strings.Contains(command, "<") ||
		strings.Contains(command, "`") || strings.Contains(command, "$(") {
		return false
	}
	// Split simple command chains and validate every segment. Pipes are fine
	// only when every stage is a known read-only command.
	normalized := strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n", "|", "\n").Replace(command)
	for _, segment := range strings.Split(normalized, "\n") {
		fields := strings.Fields(strings.TrimSpace(segment))
		if len(fields) == 0 {
			continue
		}
		name := filepath.Base(fields[0])
		switch name {
		case "cd", "pwd", "ls", "cat", "head", "tail", "grep", "egrep", "rg", "find", "wc", "sort", "uniq", "cut", "awk", "jq", "stat", "file", "readlink", "realpath", "tree", "du", "df", "test", "true", "false":
		case "sed":
			if strings.Contains(" "+strings.Join(fields[1:], " ")+" ", " -i ") || strings.Contains(" "+strings.Join(fields[1:], " ")+" ", " --in-place") {
				return false
			}
		case "git":
			if len(fields) < 2 {
				return false
			}
			switch fields[1] {
			case "status", "log", "show", "diff", "rev-parse", "ls-tree", "ls-files", "branch", "merge-base", "grep", "blame", "describe", "tag":
			default:
				return false
			}
		default:
			return false
		}
		joined := " " + strings.Join(fields[1:], " ") + " "
		if name == "find" && (strings.Contains(joined, " -delete ") || strings.Contains(joined, " -exec ") || strings.Contains(joined, " -execdir ")) {
			return false
		}
		if name == "awk" && strings.Contains(joined, "system(") {
			return false
		}
	}
	return true
}

func (r *Runtime) runTool(ctx context.Context, call domain.ToolCall, step int, requestID string) (string, error, domain.MetricSpan) {
	started := time.Now()
	span := r.baseSpan("tool", call.Name)
	span.ParentID = call.ID
	span.Step, span.RequestID = step, requestID
	span.SizeBefore = int64(len(call.Arguments))
	span.ChangedPaths = safeToolPaths(call, r.cfg.Cwd)
	finish := func(text string, err error) domain.MetricSpan {
		span.EndedAt = time.Now()
		span.DurationMS = span.EndedAt.Sub(started).Milliseconds()
		span.SizeAfter = int64(len(text))
		switch {
		case err != nil:
			span.ResultType, span.Outcome, span.ErrorCount = "error", "error", 1
		default:
			span.ResultType, span.Outcome = "text", "ok"
		}
		return span
	}
	t, ok := r.cfg.Tools.Get(call.Name)
	if !ok {
		return "", fmt.Errorf("unknown tool %q", call.Name), finish("", fmt.Errorf("unknown tool %q", call.Name))
	}
	if !json.Valid([]byte(call.Arguments)) {
		return "", fmt.Errorf("invalid JSON arguments"), finish("", fmt.Errorf("invalid JSON arguments"))
	}
	env := r.cfg.Permissions
	env.Mode = r.cfg.Mode
	env.Cwd = r.cfg.Cwd
	env.RunID = r.cfg.RunID
	env.TaskID = r.cfg.TaskID
	env.AgentID = r.cfg.AgentID
	env.SessionID = r.cfg.SessionID
	timeout := toolTimeout(call.Name)
	toolCtx, cancel := ctx, func() {}
	if timeout > 0 {
		toolCtx, cancel = context.WithTimeout(ctx, timeout)
	}
	defer cancel()
	type outcome struct {
		text string
		err  error
	}
	ch := make(chan outcome, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				ch <- outcome{err: fmt.Errorf("tool %s panicked: %v", call.Name, rec)}
			}
		}()
		text, err := t.Run(toolCtx, env, json.RawMessage(call.Arguments))
		ch <- outcome{text: text, err: err}
	}()
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	start := time.Now()
	for {
		select {
		case out := <-ch:
			return out.text, out.err, finish(out.text, out.err)
		case <-ticker.C:
			r.publish("tool.running", "", map[string]any{"agent_id": r.cfg.AgentID, "name": call.Name, "elapsed_seconds": int(time.Since(start).Seconds())})
		case <-toolCtx.Done():
			if ctx.Err() != nil {
				err := ctx.Err()
				return "", err, finish("", err)
			}
			err := fmt.Errorf("tool %s timed out after %s; narrow the request or add filters", call.Name, timeout)
			return "", err, finish("", err)
		}
	}
}

// safeToolPaths extracts only file paths from tool arguments for metrics; the
// arguments themselves (and file contents) are never persisted in metrics.
func safeToolPaths(call domain.ToolCall, cwd string) []string {
	var in struct {
		Path string `json:"path"`
	}
	if json.Unmarshal([]byte(call.Arguments), &in) != nil || strings.TrimSpace(in.Path) == "" {
		return nil
	}
	switch call.Name {
	case "read_file", "write_file", "edit_file", "list_dir", "glob", "grep":
	default:
		return nil
	}
	p := strings.TrimSpace(in.Path)
	if filepath.IsAbs(p) {
		if rel, err := filepath.Rel(cwd, p); err == nil {
			p = rel
		}
	}
	return []string{filepath.ToSlash(filepath.Clean(p))}
}

func toolTimeout(name string) time.Duration {
	switch name {
	case "grep":
		return 60 * time.Second
	case "glob", "list_dir", "read_file", "web_fetch", "web_search", "git":
		return 30 * time.Second
	case "shell", "shell_background", "run_check":
		return 10 * time.Minute
	case "ask_user":
		// A human decides when to answer; only the run or cancel stops it.
		return 0
	default:
		return 120 * time.Second
	}
}

func (r *Runtime) publish(typ, text string, payload any) {
	ev := domain.Event{
		Time: time.Now(), SessionID: r.cfg.SessionID, RunID: r.cfg.RunID,
		TaskID: r.cfg.TaskID, AgentID: r.cfg.AgentID,
		Type: typ, Text: text, Payload: payload,
	}
	if r.cfg.Events != nil {
		r.cfg.Events.Publish(ev)
	}
	if r.cfg.OnEvent != nil {
		r.cfg.OnEvent(ev)
	}
}

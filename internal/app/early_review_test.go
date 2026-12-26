package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/tracker"
)

type earlyReviewClient struct {
	mu                   sync.Mutex
	workerCalls          map[string]int
	reviewCalls          int
	planned              bool
	bRunning             bool
	reviewedOK           bool
	earlyReviewSawWorker bool
	logs                 []string

	bStarted  chan struct{}
	finishB   chan struct{}
	bCanceled chan struct{}
	startOnce sync.Once
}

func newEarlyReviewClient() *earlyReviewClient {
	return &earlyReviewClient{
		workerCalls: map[string]int{},
		bStarted:    make(chan struct{}),
		finishB:     make(chan struct{}),
		bCanceled:   make(chan struct{}),
	}
}

func hasTool(req llm.Request, name string) bool {
	for _, tool := range req.Tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func systemContent(req llm.Request) string {
	for _, msg := range req.Messages {
		if msg.Role == domain.RoleSystem {
			return msg.Content
		}
	}
	return ""
}

func reviewBoardIDs(req llm.Request) []string {
	if len(req.Messages) == 0 {
		return nil
	}
	prompt := req.Messages[len(req.Messages)-1].Content
	start := strings.Index(prompt, "Reviewable tasks")
	end := strings.Index(prompt, "Other tasks")
	if start < 0 || end <= start {
		return nil
	}
	var ids []string
	for _, line := range strings.Split(prompt[start:end], "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "- board_id=") {
			continue
		}
		id := strings.TrimSpace(strings.TrimPrefix(line, "- board_id="))
		if fields := strings.Fields(id); len(fields) > 0 {
			ids = append(ids, fields[0])
		}
	}
	return ids
}

func usageDone(sink func(llm.Event) error, text string) error {
	if text != "" {
		if err := sink(llm.Event{Type: llm.EventText, Text: text}); err != nil {
			return err
		}
	}
	if err := sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{Requests: 1, PromptTokens: 10, CompletionTokens: 2}}); err != nil {
		return err
	}
	return sink(llm.Event{Type: llm.EventDone})
}

func toolThenDone(sink func(llm.Event) error, id, name, args string) error {
	if err := sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: id, Name: name, Arguments: args}}); err != nil {
		return err
	}
	return usageDone(sink, "")
}

func (c *earlyReviewClient) Stream(ctx context.Context, _ llm.Model, req llm.Request, sink func(llm.Event) error) error {
	if hasTool(req, "submit_plan") && !hasTool(req, "review_results") {
		c.mu.Lock()
		first := !c.planned
		c.planned = true
		c.mu.Unlock()
		if first {
			plan := map[string]any{
				"goal":       "create two independent files",
				"acceptance": []string{"pkg-a/a.txt and pkg-b/b.txt exist"},
				"tasks": []map[string]any{
					{"id": "a", "title": "Task A", "spec": "Write pkg-a/a.txt", "complexity": 1, "priority": 3, "worker": "coder", "write_scope": []string{"pkg-a/a.txt"}, "acceptance": []string{"pkg-a/a.txt exists"}},
					{"id": "b", "title": "Task B", "spec": "Write pkg-b/b.txt", "complexity": 1, "priority": 3, "worker": "coder", "write_scope": []string{"pkg-b/b.txt"}, "acceptance": []string{"pkg-b/b.txt exists"}},
				},
			}
			raw, _ := json.Marshal(plan)
			return toolThenDone(sink, "plan", "submit_plan", string(raw))
		}
		return usageDone(sink, "planned")
	}
	if hasTool(req, "review_results") {
		last := req.Messages[len(req.Messages)-1]
		c.mu.Lock()
		c.logs = append(c.logs, fmt.Sprintf("review call tool=%v role=%s content=%.120q", hasTool(req, "review_results"), last.Role, last.Content))
		c.mu.Unlock()
		if last.Role == domain.RoleTool && strings.Contains(last.Content, "Approved") {
			return usageDone(sink, "review complete")
		}
		ids := reviewBoardIDs(req)
		c.mu.Lock()
		c.reviewCalls++
		running := c.bRunning
		if running {
			c.earlyReviewSawWorker = true
		}
		c.reviewedOK = true
		c.logs = append(c.logs, fmt.Sprintf("review ids=%v running=%v", ids, running))
		c.mu.Unlock()
		var decisions []map[string]string
		for _, id := range ids {
			decisions = append(decisions, map[string]string{"task_id": id, "verdict": "approve"})
		}
		raw, _ := json.Marshal(map[string]any{"decisions": decisions})
		return toolThenDone(sink, fmt.Sprintf("review-%d", c.reviewCalls), "review_results", string(raw))
	}
	system := systemContent(req)
	title := ""
	switch {
	case strings.Contains(system, "Title: Task A"):
		title = "Task A"
	case strings.Contains(system, "Title: Task B"):
		title = "Task B"
	default:
		return fmt.Errorf("unexpected model request: %s", firstLine(system))
	}
	c.mu.Lock()
	c.workerCalls[title]++
	call := c.workerCalls[title]
	c.mu.Unlock()
	if title == "Task B" && call == 1 {
		c.mu.Lock()
		c.bRunning = true
		c.mu.Unlock()
		c.startOnce.Do(func() { close(c.bStarted) })
		select {
		case <-c.finishB:
		case <-ctx.Done():
			close(c.bCanceled)
			return ctx.Err()
		}
		c.mu.Lock()
		c.bRunning = false
		c.mu.Unlock()
	}
	path := "pkg-a/a.txt"
	if title == "Task B" {
		path = "pkg-b/b.txt"
	}
	if call == 1 {
		raw, _ := json.Marshal(map[string]string{"path": path, "content": title + "\n"})
		return toolThenDone(sink, "write", "write_file", string(raw))
	}
	return usageDone(sink, "completed "+title)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

func TestEarlyBranchReviewKeepsUnrelatedWorkerRunning(t *testing.T) {
	ctx := t.Context()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	global := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	const yaml = `version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    max_parallel: 2
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true, reasoning: false, effort: false}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
    workers:
      - id: coder
        model: fake/model
        complexity: [1]
        instances: 2
    limits: {max_parallel: 2, max_iterations: 3}
`
	if err := os.WriteFile(global, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	b7Git(t, dir, "init", "-q")
	b7Git(t, dir, "config", "user.email", "early@example.com")
	b7Git(t, dir, "config", "user.name", "early")
	b7Git(t, dir, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b7Git(t, dir, "add", ".")
	b7Git(t, dir, "commit", "-qm", "init")

	client := newEarlyReviewClient()
	a, err := New(ctx, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	a.mu.Lock()
	a.clients = map[string]llm.Client{"fake": client}
	a.mu.Unlock()

	svc := a.Conclave()
	if err := svc.Send(ctx, "create two independent files"); err != nil {
		t.Fatal(err)
	}
	if svc.Snapshot().Run.Phase != domain.RunApproval {
		t.Fatalf("phase after plan = %s", svc.Snapshot().Run.Phase)
	}
	if err := svc.Approve(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case <-client.bStarted:
	case <-time.After(10 * time.Second):
		t.Fatalf("task B never started; phase=%s error=%s", svc.Snapshot().Run.Phase, svc.Snapshot().Run.Error)
	}

	runID := svc.Snapshot().Run.ID
	statusByTitle := func() map[string]tracker.Task {
		out := map[string]tracker.Task{}
		tasks, err := a.Tracker().ByBatch(context.Background(), runID)
		if err != nil {
			return out
		}
		for _, task := range tasks {
			out[task.Title] = task
		}
		return out
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		snap := svc.Snapshot()
		if snap.Run.Phase == domain.RunFailed {
			t.Fatalf("run failed during early review: %s", snap.Run.Error)
		}
		tasks := statusByTitle()
		aTask, bTask := tasks["Task A"], tasks["Task B"]
		if aTask.Status == tracker.StatusDone && bTask.Status == tracker.StatusInProgress {
			client.mu.Lock()
			reviewed := client.reviewedOK && client.earlyReviewSawWorker
			client.mu.Unlock()
			if !reviewed {
				t.Fatalf("Task A became done without an early review while Task B was running")
			}
			if data, err := os.ReadFile(filepath.Join(snap.Run.IntegrationDir, "pkg-a", "a.txt")); err == nil && string(data) == "Task A\n" {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("early review did not complete: phase=%s error=%s tasks=%+v", snap.Run.Phase, snap.Run.Error, tasks)
		}
		time.Sleep(25 * time.Millisecond)
	}
	select {
	case <-client.bCanceled:
		t.Fatal("unrelated worker context was cancelled by early review")
	default:
	}
	close(client.finishB)
	deadline = time.Now().Add(15 * time.Second)
	for {
		snap := svc.Snapshot()
		if snap.Run.Phase == domain.RunCompleted {
			if data, err := os.ReadFile(filepath.Join(snap.Run.IntegrationDir, "pkg-b", "b.txt")); err != nil || string(data) != "Task B\n" {
				t.Fatalf("second branch not integrated: %q %v", data, err)
			}
			break
		}
		if snap.Run.Phase == domain.RunFailed {
			client.mu.Lock()
			logs := append([]string(nil), client.logs...)
			client.mu.Unlock()
			t.Fatalf("run failed after early review: %s logs=%v", snap.Run.Error, logs)
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not complete: phase=%s error=%s", snap.Run.Phase, snap.Run.Error)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

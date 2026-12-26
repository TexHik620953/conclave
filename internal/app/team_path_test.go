package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
)

type teamPathClient struct {
	mu       sync.Mutex
	planned  bool
	reviewed int
}

func (c *teamPathClient) Stream(ctx context.Context, _ llm.Model, req llm.Request, sink func(llm.Event) error) error {
	if hasTool(req, "submit_plan") && !hasTool(req, "review_results") {
		c.mu.Lock()
		first := !c.planned
		c.planned = true
		c.mu.Unlock()
		if first {
			plan := map[string]any{
				"goal": "create hello.txt",
				"tasks": []map[string]any{{
					"id": "hello", "title": "Write hello.txt", "spec": "Write hello.txt with hello",
					"complexity": 1, "priority": 3, "worker": "coder",
					"write_scope": []string{"hello.txt"}, "acceptance": []string{"hello.txt exists"},
				}},
			}
			raw, _ := json.Marshal(plan)
			return toolThenDone(sink, "plan", "submit_plan", string(raw))
		}
		return usageDone(sink, "planned")
	}
	if hasTool(req, "review_results") {
		last := req.Messages[len(req.Messages)-1]
		if last.Role == domain.RoleTool && strings.Contains(last.Content, "Approved") {
			return usageDone(sink, "review complete")
		}
		var decisions []map[string]string
		for _, id := range reviewBoardIDs(req) {
			decisions = append(decisions, map[string]string{"task_id": id, "verdict": "approve"})
		}
		c.mu.Lock()
		c.reviewed++
		c.mu.Unlock()
		raw, _ := json.Marshal(map[string]any{"decisions": decisions})
		return toolThenDone(sink, "review", "review_results", string(raw))
	}
	system := systemContent(req)
	if !strings.Contains(system, "Title: Write hello.txt") {
		return usageDone(sink, "completed")
	}
	if strings.Contains(req.Messages[len(req.Messages)-1].Content, "wrote ") {
		return usageDone(sink, "created hello.txt")
	}
	if len(req.Messages) > 1 {
		for _, msg := range req.Messages {
			if msg.Role == domain.RoleTool && strings.Contains(msg.Content, "wrote ") {
				return usageDone(sink, "created hello.txt")
			}
		}
	}
	raw, _ := json.Marshal(map[string]string{"path": "hello.txt", "content": "hello\n"})
	return toolThenDone(sink, "write", "write_file", string(raw))
}

func TestTeamProductionPathRunsIntegrationVerificationAtFinish(t *testing.T) {
	ctx := t.Context()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	global := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	const yaml = `version: 1
default_profile: default
verification:
  commands: ["test -e hello.txt"]
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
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
        instances: 1
    limits: {max_parallel: 1, max_iterations: 3}
`
	if err := os.WriteFile(global, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	b7Git(t, dir, "init", "-q")
	b7Git(t, dir, "config", "user.email", "team@example.com")
	b7Git(t, dir, "config", "user.name", "team")
	b7Git(t, dir, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b7Git(t, dir, "add", ".")
	b7Git(t, dir, "commit", "-qm", "init")

	client := &teamPathClient{}
	a, err := New(ctx, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	a.mu.Lock()
	a.clients = map[string]llm.Client{"fake": client}
	a.mu.Unlock()
	svc := a.Conclave()
	if err := svc.Send(ctx, "make hello.txt"); err != nil {
		t.Fatal(err)
	}
	if svc.Snapshot().Run.Phase != domain.RunApproval {
		t.Fatalf("phase after plan = %s", svc.Snapshot().Run.Phase)
	}
	if err := svc.Approve(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for {
		snap := svc.Snapshot()
		if snap.Run.Phase == domain.RunCompleted {
			if snap.Run.IntegrationVerifyStatus != "passed" || !strings.Contains(snap.Run.IntegrationVerifyOutput, "test -e hello.txt") {
				t.Fatalf("integration verification = %q %q", snap.Run.IntegrationVerifyStatus, snap.Run.IntegrationVerifyOutput)
			}
			data, err := os.ReadFile(filepath.Join(snap.Run.IntegrationDir, "hello.txt"))
			if err != nil || string(data) != "hello\n" {
				t.Fatalf("integration hello.txt = %q %v", data, err)
			}
			if len(snap.Run.Tasks) != 1 || snap.Run.Tasks[0].Status != domain.TaskDone {
				t.Fatalf("run tasks = %+v", snap.Run.Tasks)
			}
			return
		}
		if snap.Run.Phase == domain.RunFailed {
			t.Fatalf("run failed: %s", snap.Run.Error)
		}
		if time.Now().After(deadline) {
			t.Fatalf("run did not complete: phase=%s error=%s", snap.Run.Phase, snap.Run.Error)
		}
		time.Sleep(25 * time.Millisecond)
	}
}

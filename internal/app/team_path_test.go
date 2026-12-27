package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
)

type teamPathClient struct {
	planned atomic.Bool
}

func (c *teamPathClient) Stream(ctx context.Context, _ llm.Model, req llm.Request, sink func(llm.Event) error) error {
	if hasTool(req, "submit_plan") && !hasTool(req, "review_results") {
		if !c.planned.Swap(true) {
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
		raw, _ := json.Marshal(map[string]any{"decisions": decisions})
		return toolThenDone(sink, "review", "review_results", string(raw))
	}
	system := systemContent(req)
	if !strings.Contains(system, "Title: Write hello.txt") {
		return usageDone(sink, "completed")
	}
	for _, msg := range req.Messages {
		if msg.Role == domain.RoleTool && strings.Contains(msg.Content, "wrote ") {
			return usageDone(sink, "created hello.txt")
		}
	}
	raw, _ := json.Marshal(map[string]string{"path": "hello.txt", "content": "hello\n"})
	return toolThenDone(sink, "write", "write_file", string(raw))
}

func writeTeamConfig(t *testing.T, slots int, checks ...string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	global := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	yaml := fmt.Sprintf(`version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    max_parallel: %[1]d
    models:
      model: {context: 8192, max_output: 1024, capabilities: {tools: true}}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
    workers:
      - {id: coder, model: fake/model, complexity: [1], instances: %[1]d}
    limits: {max_parallel: %[1]d, max_iterations: 3}
`, slots)
	if len(checks) != 0 {
		commands, _ := json.Marshal(checks)
		yaml += "verification:\n  commands: " + string(commands) + "\n"
	}
	if err := os.WriteFile(global, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
}

func teamRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	teamGit(t, dir, "init", "-q")
	teamGit(t, dir, "config", "user.email", "team@example.com")
	teamGit(t, dir, "config", "user.name", "team")
	teamGit(t, dir, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	teamGit(t, dir, "add", ".")
	teamGit(t, dir, "commit", "-qm", "init")
	return dir
}

func startTestTeam(t *testing.T, client llm.Client, goal string) *App {
	t.Helper()
	ctx := t.Context()
	a, err := New(ctx, teamRepo(t), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	a.mu.Lock()
	a.clients = map[string]llm.Client{"fake": client}
	a.mu.Unlock()
	svc := a.Conclave()
	if err := svc.Send(ctx, goal); err != nil {
		t.Fatal(err)
	}
	if svc.Snapshot().Run.Phase != domain.RunApproval {
		t.Fatalf("phase after plan = %s", svc.Snapshot().Run.Phase)
	}
	if err := svc.Approve(ctx); err != nil {
		t.Fatal(err)
	}
	return a
}

func TestTeamProductionPathRunsIntegrationVerificationAtFinish(t *testing.T) {
	writeTeamConfig(t, 1, "test -e hello.txt")
	svc := startTestTeam(t, &teamPathClient{}, "make hello.txt").Conclave()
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

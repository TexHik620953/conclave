package web

import (
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/app"
	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/questions"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
	"github.com/texhik/conclave/internal/usage"
)

var browser = flag.Bool("browser", false, "run Chrome against the embedded web UI")

func browserRoot(t *testing.T) (string, []string) {
	t.Helper()
	if !*browser {
		t.Skip("run npm run test:browser in web")
	}
	root := t.TempDir()
	browserEnv := os.Environ()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	return root, browserEnv
}

func TestWorkspaceBrowser(t *testing.T) {
	root, browserEnv := browserRoot(t)
	project := filepath.Join(root, "First Project")
	if _, err := config.EnsureSeed(project); err != nil {
		t.Fatal(err)
	}
	// Seed a real blocked task without starting a model or registering a recent project.
	a, err := app.New(t.Context(), project, "")
	if err != nil {
		t.Fatal(err)
	}
	task, err := a.Tracker().Create(t.Context(), tracker.CreateInput{
		Title: "Check workspace links", Complexity: 2, Status: tracker.StatusReady, CreatedBy: "worker",
	}, "worker")
	if err != nil {
		t.Fatal(err)
	}
	question, err := a.Questions().Create(t.Context(), questions.Set{
		TaskID: task.ID, Title: "Choose a name",
		Questions: []questions.Question{{ID: "name", Text: "Name?", Type: "text"}},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	runBrowser(t, browserEnv, "workspaces", root, task.ID, question.ID)
}

func TestTeamBrowser(t *testing.T) {
	root, env := browserRoot(t)
	project := filepath.Join(root, "Team Project")
	if _, err := config.EnsureSeed(project); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(project, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	now := time.Now()
	for _, phase := range []domain.RunPhase{domain.RunCompleted, domain.RunCancelled, domain.RunFailed, domain.RunPaused, domain.RunPlanning, domain.RunApproval} {
		s := domain.Session{
			ID: "ses_" + string(phase), Mode: domain.ModeConclave, Cwd: project,
			CreatedAt: now, UpdatedAt: now, Title: "Team " + string(phase),
			ConclaveMessages: []domain.Message{
				{ID: "start", Role: domain.RoleUser, Content: "Check the report"},
				{ID: "call", Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c1", Name: "list_tasks", Arguments: "{}"}}},
				{ID: "result", Role: domain.RoleTool, ToolCallID: "c1", Name: "list_tasks", Content: "Report checked"},
			},
		}
		run := domain.Run{ID: "run_" + string(phase), SessionID: s.ID, Phase: phase, Goal: "Check the report", CreatedAt: now, UpdatedAt: now}
		if phase == domain.RunApproval {
			run.Plan = &domain.Plan{Goal: run.Goal, Tasks: []domain.Task{{ID: "QA", WorkerID: "verifier", Title: "Check output"}}}
		}
		if phase == domain.RunCompleted {
			s.ConclaveMessages[1].ToolCalls[0].Name = "finish_run"
			s.ConclaveMessages[2].Name = "finish_run"
			run.IntegrationBranch = "conclave/demo/integration"
			run.IntegrationVerifyStatus = "passed"
			run.Tasks = []domain.Task{{ID: "first", Status: domain.TaskDone}, {ID: "old", Status: domain.TaskCanceled}}
		}
		if phase == domain.RunFailed || phase == domain.RunPaused {
			run.Error = "Review needs attention"
		}
		if err := st.SaveSession(ctx, &s); err != nil {
			t.Fatal(err)
		}
		if err := st.SaveRun(ctx, &run); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	runBrowser(t, env, "team", project)
}

func TestChatBrowser(t *testing.T) {
	root, env := browserRoot(t)
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ Messages []struct{ Content string } }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) == 0 {
			http.Error(w, "missing messages", 400)
			return
		}
		n := calls.Add(1)
		if n == 2 {
			http.Error(w, "test provider rejected regeneration", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if n == 4 && req.Messages[len(req.Messages)-1].Content == "stop this request" {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Partial response\"}}]}\n\n")
			w.(http.Flusher).Flush()
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
				t.Error("stop did not cancel the provider request")
			}
			return
		}
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Answer %d\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":12,\"completion_tokens\":3}}\n\ndata: [DONE]\n\n", n)
	}))
	defer provider.Close()
	path := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(fmt.Sprintf(`version: 1
default_profile: default
providers:
  fake:
    base_url: %s/v1
    api_key: fake
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true, effort: true}
      second:
        context: 4096
        max_output: 512
        capabilities: {tools: true, effort: true}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
`, provider.URL)), 0600); err != nil {
		t.Fatal(err)
	}
	runBrowser(t, env, "chat", root)
}

func TestSettingsBrowser(t *testing.T) {
	root, env := browserRoot(t)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/models") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":[{"id":"model","context_length":8192,"top_provider":{"max_completion_tokens":1024}},{"id":"extra","context_length":4096}]}`)
	}))
	defer provider.Close()
	path := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := fmt.Sprintf(`version: 1
default_profile: default
permissions: {shell: deny}
providers:
  fake:
    base_url: %s/v1
    api_key: saved-key
    max_parallel: 4
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
    workers:
      - id: coder
        model: fake/model
        effort: medium
        complexity: [1, 2, 3]
        instances: 2
    limits: {max_parallel: 8, max_iterations: 6}
mcp:
  local:
    type: stdio
    command: [npx, -y, pkg]
    environment:
      TOKEN: ${SOME_MCP_TOKEN}
search:
  provider: tavily
  api_key: search-key
  max_results: 5
server:
  address: 127.0.0.1:8787
`, provider.URL)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "Policy")
	if err := os.MkdirAll(filepath.Dir(config.ProjectPath(project)), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.ProjectPath(project), []byte("version: 1\npermissions: {shell: allow, network: deny}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	runBrowser(t, env, "settings", project)
}

func TestUsageBrowser(t *testing.T) {
	root, env := browserRoot(t)
	path := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    api_key: fake
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true}
      second:
        context: 4096
        max_output: 512
        capabilities: {tools: true}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "Usage Project")
	if err := os.MkdirAll(filepath.Join(project, ".conclave"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(project, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	base := time.Now().UTC().Add(-3 * time.Hour)
	for _, session := range []*domain.Session{
		{ID: "ses_alpha", Title: "Refactor settings", Cwd: project, Mode: domain.ModeBuild, Model: "fake/model", Effort: "medium", CreatedAt: base, UpdatedAt: base.Add(2 * time.Hour), Messages: []domain.Message{{Role: domain.RoleUser, Content: "hi"}}},
		{ID: "ses_beta", Title: "Fix history", Cwd: project, Mode: domain.ModeBuild, Model: "fake/model", Effort: "medium", CreatedAt: base, UpdatedAt: base.Add(time.Hour), Messages: []domain.Message{{Role: domain.RoleUser, Content: "hi"}}},
	} {
		if err := st.SaveSession(ctx, session); err != nil {
			t.Fatal(err)
		}
	}
	u, err := usage.New(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []usage.Record{
		{SessionID: "", TaskID: "T-9", Provider: "fake", Model: "model", Source: "worker", InputTokens: 100, OutputTokens: 50, Requests: 1, LastContext: 100, ContextWindow: 8192, CreatedAt: base},
		{SessionID: "ses_beta", Provider: "fake", Model: "model", Source: "chat", InputTokens: 700, OutputTokens: 200, Requests: 2, LastContext: 400, ContextWindow: 8192, CreatedAt: base.Add(time.Hour)},
		{SessionID: "ses_alpha", Provider: "fake", Model: "second", Source: "chat", InputTokens: 500, OutputTokens: 100, Requests: 1, LastContext: 300, ContextWindow: 4096, CreatedAt: base.Add(90 * time.Minute)},
		{SessionID: "ses_alpha", TaskID: "CNC-1", Provider: "fake", Model: "model", Source: "chat", InputTokens: 1200, OutputTokens: 300, CachedTokens: 400, ReasoningTokens: 50, Requests: 3, LastContext: 800, ContextWindow: 8192, CreatedAt: base.Add(2 * time.Hour)},
	} {
		if err := u.Add(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	runBrowser(t, env, "usage", project)
}

func TestAgentsBrowser(t *testing.T) {
	root, env := browserRoot(t)
	path := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    api_key: fake
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "Agents Project")
	if err := os.MkdirAll(filepath.Join(project, ".conclave"), 0o755); err != nil {
		t.Fatal(err)
	}
	runBrowser(t, env, "agents", project)
}

func TestQuestionsBrowser(t *testing.T) {
	root, env := browserRoot(t)
	path := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    api_key: fake
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "Questions Project")
	if err := os.MkdirAll(filepath.Join(project, ".conclave"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(project, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	tr, err := tracker.New(st.DB(), project)
	if err != nil {
		t.Fatal(err)
	}
	task, err := tr.Create(ctx, tracker.CreateInput{Title: "Implement feature", Complexity: 2, Status: tracker.StatusReady, CreatedBy: "worker"}, "worker")
	if err != nil {
		t.Fatal(err)
	}
	q, err := questions.New(st.DB(), tr, event.New())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Create(ctx, questions.Set{
		TaskID: task.ID, AgentID: "worker", Title: "Choose the API shape", Category: "decision",
		TaskContext: "Task context text", AgentContext: "Agent context text",
		Questions: []questions.Question{
			{ID: "shape", Text: "Which API shape?", Type: "single", Required: true, Options: []questions.Option{
				{ID: "rest", Label: "REST", Description: "Simple HTTP endpoints"},
				{ID: "grpc", Label: "gRPC", Recommended: true, Description: "Typed RPC"},
			}},
			{ID: "why", Text: "Why this choice?", Type: "text"},
		},
	}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := q.Create(ctx, questions.Set{
		TaskID: task.ID, AgentID: "worker", Title: "Select logging", Category: "clarification",
		Questions: []questions.Question{{ID: "logs", Text: "Log format?", Type: "multiple", Required: true, Options: []questions.Option{
			{ID: "pretty", Label: "Pretty"}, {ID: "json", Label: "JSON"},
		}}},
	}, true); err != nil {
		t.Fatal(err)
	}
	answered, err := q.Create(ctx, questions.Set{
		TaskID: task.ID, AgentID: "worker", Title: "Already answered", Category: "clarification",
		Questions: []questions.Question{{ID: "ok", Text: "Proceed?", Type: "single", Required: true, Options: []questions.Option{{ID: "yes", Label: "Yes"}}}},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Answer(ctx, answered.ID, map[string]questions.Question{"ok": {ID: "ok", Selected: []string{"yes"}}}, "ai"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	runBrowser(t, env, "questions", project)
}

func TestBoardBrowser(t *testing.T) {
	root, env := browserRoot(t)
	path := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    api_key: fake
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "Board Project")
	if err := os.MkdirAll(filepath.Join(project, ".conclave"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(project, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	tr, err := tracker.New(st.DB(), project)
	if err != nil {
		t.Fatal(err)
	}
	task, err := tr.Create(ctx, tracker.CreateInput{
		Title: "Implement API", Description: "Build endpoints", Context: "Backend context",
		Complexity: 3, Priority: 5, Status: tracker.StatusReady, Component: "backend",
		Labels: []string{"go", "api"}, Acceptance: []string{"tests pass"}, CreatedBy: "user",
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := tr.ClaimNext(ctx, "coder", []tracker.WorkerSlot{{ID: "coder", Complexities: []int{3}}}, time.Minute)
	if err != nil || claimed == nil {
		t.Fatalf("claim: %#v %v", claimed, err)
	}
	if err := tr.StartTask(ctx, task.ID, "coder"); err != nil {
		t.Fatal(err)
	}
	attempt, err := tr.StartAttempt(ctx, task.ID, 1, "agent_worker", "coder", "fake/model")
	if err != nil {
		t.Fatal(err)
	}
	tr.Log(ctx, task.ID, attempt.ID, "info", "assistant", "Implementing API")
	tr.Log(ctx, task.ID, attempt.ID, "info", "tool_call", `shell {"command":"go test ./..."}`)
	tr.Log(ctx, task.ID, attempt.ID, "info", "tool_result", "ok")
	if err := tr.SetExecution(ctx, task.ID, "feature/api", "abcdef1234567890", "run_1"); err != nil {
		t.Fatal(err)
	}
	tr.FinishAttempt(ctx, attempt.ID, "review", "feature/api", "abcdef1234567890")
	if _, err := tr.Transition(ctx, task.ID, tracker.StatusReview, "coder"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.SaveResult(ctx, task.ID, attempt.ID, 1, "Implemented API successfully"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO task_blockers(task_id,kind,ref_id,reason,created_at,resolved_at)
		VALUES (?, 'dependency', 'OLD-1', 'dependency completed', ?, ?)`, task.ID, time.Now().Format(time.RFC3339Nano), time.Now().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.AddComment(ctx, task.ID, "user", "Looks good"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Create(ctx, tracker.CreateInput{
		Title: "Write docs", Description: "Document API", Complexity: 2, Priority: 2,
		Status: tracker.StatusBacklog, Component: "docs", Labels: []string{"docs"}, CreatedBy: "user",
	}, "user"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	runBrowser(t, env, "board", project)
}

func TestBoardHistoryBrowser(t *testing.T) {
	root, env := browserRoot(t)
	path := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    api_key: fake
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "History Project")
	if err := os.MkdirAll(filepath.Join(project, ".conclave"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(project, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	tr, err := tracker.New(st.DB(), project)
	if err != nil {
		t.Fatal(err)
	}
	moveDone := func(id string) {
		t.Helper()
		for _, status := range []tracker.TaskStatus{tracker.StatusClaimed, tracker.StatusInProgress, tracker.StatusReview, tracker.StatusDone} {
			if _, err := tr.Transition(ctx, id, status, "test"); err != nil {
				t.Fatalf("transition %s: %v", id, err)
			}
		}
	}
	doneIDs := map[string]string{}
	for i := 1; i <= 5; i++ {
		title := fmt.Sprintf("Completed task %d", i)
		task, err := tr.Create(ctx, tracker.CreateInput{
			Title: title, Description: title, Complexity: 1, Priority: 3,
			Status: tracker.StatusReady, CreatedBy: "user",
		}, "user")
		if err != nil {
			t.Fatal(err)
		}
		moveDone(task.ID)
		doneIDs[title] = task.ID
	}
	old, err := tr.Create(ctx, tracker.CreateInput{
		Title: "Old replaced task", Description: "Superseded requirement", Complexity: 1, Priority: 3,
		Status: tracker.StatusReady, CreatedBy: "user",
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.TransitionAt(ctx, old.ID, 0, tracker.StatusCancelled, "test", "superseded by replacement"); err != nil {
		t.Fatal(err)
	}
	replacement, err := tr.Create(ctx, tracker.CreateInput{
		Title: "Replacement task", Description: "Replaces the cancelled task", Complexity: 1, Priority: 4,
		Status: tracker.StatusReady, CreatedBy: "master", RunID: "run_alpha", BatchID: "run_alpha",
		ReplacesTaskID: old.ID,
	}, "master")
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []tracker.TaskStatus{tracker.StatusClaimed, tracker.StatusInProgress, tracker.StatusReview} {
		if _, err := tr.Transition(ctx, replacement.ID, status, "test"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tr.SaveResult(ctx, replacement.ID, "att_done", 1, "Implemented and verified"); err != nil {
		t.Fatal(err)
	}
	if err := tr.SetVerification(ctx, replacement.ID, "passed", "verification: passed\n- go test ./...: exit 0"); err != nil {
		t.Fatal(err)
	}
	if err := tr.SetExecution(ctx, replacement.ID, "feature/replacement", "abc123def456", "run_alpha"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Transition(ctx, replacement.ID, tracker.StatusDone, "test"); err != nil {
		t.Fatal(err)
	}
	doneIDs["Replacement task"] = replacement.ID
	beta, err := tr.Create(ctx, tracker.CreateInput{
		Title: "Run beta task", Description: "Second run", Complexity: 1, Priority: 3,
		Status: tracker.StatusReady, CreatedBy: "master", RunID: "run_beta", BatchID: "run_beta",
	}, "master")
	if err != nil {
		t.Fatal(err)
	}
	moveDone(beta.ID)
	doneIDs["Run beta task"] = beta.ID
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	runBrowser(t, env, "board-history", project, old.ID, replacement.ID, doneIDs["Completed task 2"])
}

func runBrowser(t *testing.T, browserEnv []string, script string, args ...string) {
	t.Helper()
	s := NewServer()
	defer func() {
		for _, ws := range s.workspaces {
			_ = ws.App.Close()
		}
		s.global.Close()
	}()
	srv := httptest.NewServer(s.Handler())
	defer srv.Close()
	cmd := exec.CommandContext(t.Context(), "node", append([]string{"../../web/e2e/" + script + ".mjs", srv.URL}, args...)...)
	cmd.Env = browserEnv
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

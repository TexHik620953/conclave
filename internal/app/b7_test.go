package app

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
)

func b7Git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func b7CopyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, info.Mode().Perm())
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestMovedWorkspaceNeedsConfirmationBeforeResumingOldPaths(t *testing.T) {
	ctx := t.Context()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	global := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte(`version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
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
        complexity: [1]
        instances: 1
    limits: {max_parallel: 1, max_iterations: 3}
`), 0o600); err != nil {
		t.Fatal(err)
	}

	oldDir := t.TempDir()
	b7Git(t, oldDir, "init", "-q")
	b7Git(t, oldDir, "config", "user.email", "b7@example.com")
	b7Git(t, oldDir, "config", "user.name", "b7")
	b7Git(t, oldDir, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(oldDir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	b7Git(t, oldDir, "add", ".")
	b7Git(t, oldDir, "commit", "-qm", "init")
	b7Git(t, oldDir, "remote", "add", "origin", "https://example.com/team/moved.git")
	if err := os.MkdirAll(filepath.Join(oldDir, ".conclave"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(oldDir, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := tracker.New(st.DB(), oldDir)
	if err != nil {
		t.Fatal(err)
	}
	originalID := tr.Project().ID
	task, err := tr.Create(ctx, tracker.CreateInput{Title: "history from old disk", Complexity: 1, Priority: 3, Status: tracker.StatusReady, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	tr.SetQueueRunning(ctx, true)
	now := time.Now()
	sess := &domain.Session{ID: "ses_moved", Title: "Saved conversation", Cwd: oldDir, Mode: domain.ModeConclave, Model: "fake/model", Effort: "medium", CreatedAt: now, UpdatedAt: now}
	if err := st.SaveSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	oldRun := &domain.Run{
		ID: "run_moved", SessionID: sess.ID, Phase: domain.RunPaused, Goal: "finish old work", MaxIterations: 3,
		RunDir: filepath.Join(oldDir, ".conclave", "runs", "moved"), IntegrationDir: filepath.Join(oldDir, ".conclave", "runs", "moved", "integration"),
		IntegrationBranch: "conclave/run-moved/integration",
		Tasks:             []domain.Task{{ID: task.ID, BoardID: task.ID, Title: task.Title, Status: domain.TaskPending, Complexity: 1}},
		CreatedAt:         now, UpdatedAt: now,
	}
	if err := st.SaveRun(ctx, oldRun); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	movedDir := filepath.Join(t.TempDir(), "Moved Project")
	b7CopyTree(t, oldDir, movedDir)
	b7Git(t, movedDir, "remote", "remove", "origin")

	a, err := New(ctx, movedDir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	binding := a.Tracker().Binding()
	if binding.Status != tracker.BindingNeedsConfirmation || len(binding.Candidates) != 1 || binding.Candidates[0].ID != originalID {
		t.Fatalf("moved workspace binding = %+v", binding)
	}
	if tasks, _ := a.Tracker().List(ctx, tracker.Filter{}); len(tasks) != 0 {
		t.Fatalf("unlinked workspace exposed tasks: %+v", tasks)
	}
	if a.Queue().Running() {
		t.Fatal("queue started before project binding was confirmed")
	}
	sessions, err := a.Sessions(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].ID != sess.ID {
		t.Fatalf("saved conversation history disappeared: %+v %v", sessions, err)
	}
	if err := a.BindProject(ctx, originalID, false); err != nil {
		t.Fatal(err)
	}
	if a.Tracker().Project().ID != originalID {
		t.Fatalf("project id changed after linking: %+v", a.Tracker().Project())
	}
	tasks, err := a.Tracker().List(ctx, tracker.Filter{})
	if err != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("linked history = %+v %v", tasks, err)
	}
	if a.Queue().Running() {
		t.Fatal("linking implicitly started the board queue")
	}
	if err := a.OpenConversation(ctx, sess.ID, domain.ModeConclave, false); err != nil {
		t.Fatal(err)
	}
	state := a.Conclave().Reconcile(ctx)
	if state.Code != "stale_paths" || state.Action != "stop" {
		t.Fatalf("old run reconcile = %+v", state)
	}
	if err := a.Conclave().Resume(ctx); err == nil || !strings.Contains(err.Error(), "outside the current workspace") {
		t.Fatalf("old run resumed: %v", err)
	}
	if a.Conclave().Snapshot().Run.Phase != domain.RunPaused {
		t.Fatalf("old run phase changed: %s", a.Conclave().Snapshot().Run.Phase)
	}
}

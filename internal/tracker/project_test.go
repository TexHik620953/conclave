package tracker

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/gitx"
	"github.com/texhik/conclave/internal/store"
)

func projectGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func projectRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	projectGit(t, dir, "init", "-q")
	projectGit(t, dir, "config", "user.email", "project@example.com")
	projectGit(t, dir, "config", "user.name", "project")
	projectGit(t, dir, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	projectGit(t, dir, "add", ".")
	projectGit(t, dir, "commit", "-qm", "init")
	return dir
}

func copyProjectTree(t *testing.T, src, dst string) {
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

func openProjectTracker(t *testing.T, dir string) (*Service, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(dir, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := New(st.DB(), dir)
	if err != nil {
		st.Close()
		t.Fatal(err)
	}
	return tr, st
}

func TestProjectIdentityStableAcrossOriginAddAndChange(t *testing.T) {
	dir := projectRepo(t)
	tr, st := openProjectTracker(t, dir)
	ctx := context.Background()
	original := tr.Project().ID
	if original == "" {
		t.Fatal("new project has no local id")
	}
	task, err := tr.Create(ctx, CreateInput{Title: "keep history", Complexity: 2, Status: StatusReady, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if strings.HasPrefix(original, "prj_") && len(original) != len("prj_")+16 {
		t.Fatalf("local identity should be opaque, got %q", original)
	}

	projectGit(t, dir, "remote", "add", "origin", "https://example.com/team/demo.git")
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	tr, st = openProjectTracker(t, dir)
	if tr.Project().ID != original || tr.Binding().Status != BindingLinked {
		t.Fatalf("adding origin changed identity: %+v binding=%+v", tr.Project(), tr.Binding())
	}
	tasks, err := tr.List(ctx, Filter{})
	if err != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("adding origin lost task history: %+v %v", tasks, err)
	}
	origins, _ := tr.projectOrigins(ctx, original)
	if len(origins) != 1 || origins[0] != "https://example.com/team/demo" {
		t.Fatalf("origin history after add = %v", origins)
	}

	projectGit(t, dir, "remote", "set-url", "origin", "https://example.com/team/renamed.git")
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	tr, st = openProjectTracker(t, dir)
	defer st.Close()
	if tr.Project().ID != original || tr.Binding().Status != BindingLinked {
		t.Fatalf("changing origin changed identity: %+v binding=%+v", tr.Project(), tr.Binding())
	}
	tasks, err = tr.List(ctx, Filter{})
	if err != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("changing origin lost task history: %+v %v", tasks, err)
	}
	origins, _ = tr.projectOrigins(ctx, original)
	if len(origins) != 2 {
		t.Fatalf("origin history should keep both remotes: %v", origins)
	}
}

func TestCopiedProjectWithoutOriginRequiresExplicitLink(t *testing.T) {
	oldDir := projectRepo(t)
	projectGit(t, oldDir, "remote", "add", "origin", "https://example.com/team/demo.git")
	tr, st := openProjectTracker(t, oldDir)
	ctx := context.Background()
	original := tr.Project()
	task, err := tr.Create(ctx, CreateInput{Title: "history from old drive", Complexity: 2, Status: StatusReady, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	newDir := filepath.Join(t.TempDir(), "Moved Demo")
	copyProjectTree(t, oldDir, newDir)
	projectGit(t, newDir, "remote", "remove", "origin")

	moved, movedStore := openProjectTracker(t, newDir)
	defer movedStore.Close()
	binding := moved.Binding()
	if binding.Status != BindingNeedsConfirmation {
		t.Fatalf("copy without origin binding = %+v", binding)
	}
	if moved.Project().ID != "" {
		t.Fatalf("moved workspace was silently assigned project %q", moved.Project().ID)
	}
	if len(binding.Candidates) != 1 || binding.Candidates[0].ID != original.ID || binding.Candidates[0].TaskCount != 1 {
		t.Fatalf("candidates = %+v", binding.Candidates)
	}
	foundOldPath := false
	for _, path := range binding.Candidates[0].Paths {
		if path == original.Root {
			foundOldPath = true
		}
	}
	if !foundOldPath {
		t.Fatalf("candidate paths = %v, want old root %q", binding.Candidates[0].Paths, original.Root)
	}
	if tasks, err := moved.List(ctx, Filter{}); err != nil || len(tasks) != 0 {
		t.Fatalf("unlinked board should be empty, got %+v %v", tasks, err)
	}
	if _, err := moved.Get(ctx, task.ID); err == nil {
		t.Fatal("unlinked project exposed old task")
	}
	if _, err := moved.Create(ctx, CreateInput{Title: "should fail"}, "user"); !errors.Is(err, ErrProjectBindingNeeded) {
		t.Fatalf("create while unlinked = %v", err)
	}

	linked, err := moved.BindProject(ctx, original.ID)
	if err != nil {
		t.Fatal(err)
	}
	if linked.ID != original.ID {
		t.Fatalf("linking replaced project id %q with %q", original.ID, linked.ID)
	}
	tasks, err := moved.List(ctx, Filter{})
	if err != nil || len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("linked history = %+v %v", tasks, err)
	}
	paths, _ := moved.projectPaths(ctx, original.ID)
	if len(paths) < 2 {
		t.Fatalf("path history should retain old and new roots: %v", paths)
	}
	if !strings.Contains(moved.Binding().ObservedRoot, "Moved Demo") {
		t.Fatalf("binding observed root = %+v", moved.Binding())
	}
	if err := movedStore.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, reopenedStore := openProjectTracker(t, newDir)
	defer reopenedStore.Close()
	if reopened.Binding().Status != BindingLinked || reopened.Project().ID != original.ID {
		t.Fatalf("reopen after linking = %+v project=%+v", reopened.Binding(), reopened.Project())
	}
	if tasks, _ := reopened.List(ctx, Filter{}); len(tasks) != 1 || tasks[0].ID != task.ID {
		t.Fatalf("reopen lost linked history: %+v", tasks)
	}
}

func TestRecoverInterruptedRejectsCommitIntentOutsideWorkspace(t *testing.T) {
	ctx := context.Background()
	oldDir := projectRepo(t)
	oldRepo := gitx.Repo{Dir: oldDir}
	head := projectGit(t, oldDir, "rev-parse", "HEAD")
	oldWT := filepath.Join(oldDir, ".conclave", "board", filepath.Base(oldDir), "TASK-1-a1")
	if err := oldRepo.WorktreeAdd(ctx, oldWT, "old-branch", head); err != nil {
		t.Fatal(err)
	}
	trOld, stOld := openProjectTracker(t, oldDir)
	original := trOld.Project().ID
	task, err := trOld.Create(ctx, CreateInput{Title: "old attempt", Complexity: 2, Priority: 4, Status: StatusReady, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := trOld.ClaimNext(ctx, "coder", []WorkerSlot{{ID: "coder", Complexities: []int{2}}}, time.Minute)
	if err != nil || claimed == nil || claimed.ID != task.ID {
		t.Fatalf("claim = %+v %v", claimed, err)
	}
	if err := trOld.StartTask(ctx, task.ID, "coder"); err != nil {
		t.Fatal(err)
	}
	active, err := trOld.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	attempt, err := trOld.StartAttempt(ctx, task.ID, active.Attempts, "agent", "coder", "fake/m")
	if err != nil {
		t.Fatal(err)
	}
	outcome := Outcome{
		TaskID: task.ID, AttemptID: attempt.ID, Owner: "coder", Revision: active.Revision,
		AttemptNo: active.Attempts, To: StatusReview, Branch: "old-branch", Commit: head,
		Summary: "finished at old path", VerifyStatus: "passed",
	}
	if err := trOld.PrepareCommit(ctx, outcome, oldWT, head); err != nil {
		t.Fatal(err)
	}
	if err := stOld.Close(); err != nil {
		t.Fatal(err)
	}

	newDir := projectRepo(t)
	st, err := store.Open(filepath.Join(oldDir, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	moved, err := New(st.DB(), newDir)
	if err != nil {
		t.Fatal(err)
	}
	if moved.Binding().Status != BindingNeedsConfirmation {
		t.Fatalf("expected pending binding, got %+v", moved.Binding())
	}
	if _, err := moved.BindProject(ctx, original); err != nil {
		t.Fatal(err)
	}
	if _, err := moved.RecoverInterrupted(ctx, "moved workspace"); err != nil {
		t.Fatal(err)
	}
	got, err := moved.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != StatusBlocked {
		t.Fatalf("stale commit intent was resumed: task status = %s, want blocked", got.Status)
	}
	comments, _ := moved.Comments(ctx, task.ID)
	found := false
	for _, c := range comments {
		if strings.Contains(c.Body, "outside this workspace") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing blocked recovery explanation: %+v", comments)
	}
	if now := projectGit(t, oldDir, "rev-parse", "HEAD"); now != head {
		t.Fatalf("old workspace HEAD changed: %s -> %s", head, now)
	}
	if branch := projectGit(t, oldWT, "rev-parse", "--abbrev-ref", "HEAD"); branch != "old-branch" {
		t.Fatalf("old worktree branch changed: %s", branch)
	}
}

func TestCreateFreshProjectLeavesExistingHistoryUntouched(t *testing.T) {
	oldDir := projectRepo(t)
	projectGit(t, oldDir, "remote", "add", "origin", "https://example.com/team/demo.git")
	tr, st := openProjectTracker(t, oldDir)
	ctx := context.Background()
	original := tr.Project()
	task, err := tr.Create(ctx, CreateInput{Title: "old task", Complexity: 2, Status: StatusReady, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(t.TempDir(), "Fresh Demo")
	copyProjectTree(t, oldDir, newDir)
	projectGit(t, newDir, "remote", "remove", "origin")
	moved, movedStore := openProjectTracker(t, newDir)
	defer movedStore.Close()
	if moved.Binding().Status != BindingNeedsConfirmation {
		t.Fatalf("expected pending binding: %+v", moved.Binding())
	}
	fresh, err := moved.CreateProject(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.ID == "" || fresh.ID == original.ID || moved.Binding().Status != BindingLinked {
		t.Fatalf("fresh project = %+v binding=%+v", fresh, moved.Binding())
	}
	if tasks, _ := moved.List(ctx, Filter{}); len(tasks) != 0 {
		t.Fatalf("fresh project exposed old tasks: %+v", tasks)
	}
	var storedProject string
	if err := moved.db.QueryRowContext(ctx, `SELECT project_id FROM tracker_tasks WHERE id=?`, task.ID).Scan(&storedProject); err != nil {
		t.Fatal(err)
	}
	if storedProject != original.ID {
		t.Fatalf("fresh project rewrote old task ownership: %s -> %s", original.ID, storedProject)
	}
	paths, _ := moved.projectPaths(ctx, fresh.ID)
	if len(paths) != 1 || !strings.Contains(paths[0], "Fresh Demo") {
		t.Fatalf("fresh project paths = %v", paths)
	}
	oldPaths, _ := moved.projectPaths(ctx, original.ID)
	if len(oldPaths) == 0 {
		t.Fatal("old project path history was removed")
	}
}

func TestMovedProjectWithSameOriginAutoLinksAndKeepsId(t *testing.T) {
	oldDir := projectRepo(t)
	projectGit(t, oldDir, "remote", "add", "origin", "https://example.com/team/demo.git")
	tr, st := openProjectTracker(t, oldDir)
	ctx := context.Background()
	original := tr.Project()
	if _, err := tr.Create(ctx, CreateInput{Title: "same remote", Complexity: 1, Status: StatusReady, CreatedBy: "user"}, "user"); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	newDir := filepath.Join(t.TempDir(), "Cloned Demo")
	copyProjectTree(t, oldDir, newDir)
	moved, movedStore := openProjectTracker(t, newDir)
	defer movedStore.Close()
	if moved.Binding().Status != BindingLinked || moved.Project().ID != original.ID {
		t.Fatalf("same origin move = %+v project=%+v", moved.Binding(), moved.Project())
	}
	if tasks, _ := moved.List(ctx, Filter{}); len(tasks) != 1 {
		t.Fatalf("same origin move lost tasks: %+v", tasks)
	}
	paths, _ := moved.projectPaths(ctx, original.ID)
	if len(paths) < 2 {
		t.Fatalf("same origin move did not record new path: %v", paths)
	}
}

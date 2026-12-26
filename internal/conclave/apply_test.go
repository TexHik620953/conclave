package conclave

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/verify"
)

func applyFixture(t *testing.T, cfg *config.Config) (*Service, string, string) {
	t.Helper()
	dir, tr := featureRepo(t)
	branch := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "--abbrev-ref", "HEAD"))
	git(t, dir, "checkout", "-qb", "integration")
	if err := os.WriteFile(filepath.Join(dir, "result.txt"), []byte("verified result\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", "result.txt")
	git(t, dir, "commit", "-qm", "integration result")
	git(t, dir, "checkout", "-q", branch)
	now := time.Now()
	run := &domain.Run{
		ID: "run_apply", SessionID: "ses_apply", Phase: domain.RunCompleted,
		MaxIterations: 3, TargetBranch: branch, IntegrationBranch: "integration",
		Tasks: []domain.Task{{ID: "T-1", Status: domain.TaskDone}}, CreatedAt: now, UpdatedAt: now,
	}
	svc := &Service{cfg: cfg, tasks: tr, cwd: dir, sessionID: "ses_apply", run: run}
	return svc, dir, branch
}

func applyRequest(svc *Service) (ApplyPreview, ApplyRequest) {
	preview := svc.Preview(context.Background())
	return preview, ApplyRequest{RunID: preview.RunID, ExpectedTargetSHA: preview.TargetSHA, ExpectedIntegrationSHA: preview.IntegrationSHA}
}

func TestApplyRequiresCompletedRunAndIsRepeatable(t *testing.T) {
	cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{"test -f result.txt"}}}
	svc, dir, branch := applyFixture(t, cfg)
	ctx := t.Context()
	path := filepath.Join(dir, "result.txt")
	for _, phase := range []domain.RunPhase{domain.RunPlanning, domain.RunApproval, domain.RunRunning, domain.RunReviewing, domain.RunPaused, domain.RunFailed, domain.RunCancelled} {
		svc.run.Phase = phase
		preview, req := applyRequest(svc)
		if preview.CanApply || preview.Code != "not_completed" || !strings.Contains(preview.Reason, string(phase)) {
			t.Fatalf("preview during %s = %+v", phase, preview)
		}
		if err := svc.Apply(ctx, req); err == nil || !strings.Contains(err.Error(), "not_completed") {
			t.Fatalf("apply during %s = %v", phase, err)
		}
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("result exists during %s", phase)
		}
	}
	svc.run.Phase = domain.RunCompleted
	if err := svc.Reverify(ctx); err != nil {
		t.Fatal(err)
	}
	preview, req := applyRequest(svc)
	if !preview.CanApply || preview.Code != "ready" || preview.VerificationStatus != verify.StatusPassed ||
		preview.TargetBranch != branch || preview.TargetSHA == "" || preview.IntegrationSHA == "" ||
		len(preview.Files) != 1 || preview.Files[0] != "result.txt" || !strings.Contains(preview.Diff, "+verified result") {
		t.Fatalf("preview = %+v", preview)
	}
	if err := svc.Apply(ctx, req); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "verified result\n" {
		t.Fatalf("applied result = %q %v", data, err)
	}
	applied := svc.Snapshot().Run
	if applied.AppliedAt == nil || applied.AppliedSHA == "" {
		t.Fatalf("application not recorded: %+v", applied)
	}
	head := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "HEAD"))
	if applied.AppliedSHA != head {
		t.Fatalf("applied sha = %q, head = %q", applied.AppliedSHA, head)
	}
	again := svc.Preview(ctx)
	if !again.AlreadyApplied || again.ApplicationStatus != "applied" || again.CanApply || again.Code != "already_applied" {
		t.Fatalf("repeat preview = %+v", again)
	}
	if err := svc.Apply(ctx, req); err != nil {
		t.Fatalf("repeat apply = %v", err)
	}
	if after := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "HEAD")); after != head {
		t.Fatalf("repeat apply changed HEAD: %q -> %q", head, after)
	}
}

func TestApplyRequiresExplicitUnverifiedConfirmation(t *testing.T) {
	svc, dir, _ := applyFixture(t, nil)
	ctx := t.Context()
	if err := svc.Reverify(ctx); err != nil {
		t.Fatal(err)
	}
	preview, req := applyRequest(svc)
	if !preview.CanApply || !preview.RequiresUnverifiedConfirmation || preview.VerificationStatus != verify.StatusUnverified || len(preview.Warnings) == 0 {
		t.Fatalf("unverified preview = %+v", preview)
	}
	if err := svc.Apply(ctx, req); err == nil || !strings.Contains(err.Error(), "confirm applying") {
		t.Fatalf("unverified apply without confirmation = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("refused apply changed the target branch")
	}
	req.AcceptUnverified = true
	if err := svc.Apply(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestApplySkippedVerificationIsDistinctFromPassed(t *testing.T) {
	cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{"test -f result.txt"}}}
	svc, _, _ := applyFixture(t, cfg)
	ctx := t.Context()
	if err := svc.Reverify(ctx); err != nil {
		t.Fatal(err)
	}
	svc.run.IntegrationVerifyStatus = verify.StatusSkipped
	preview, req := applyRequest(svc)
	if !preview.CanApply || !preview.RequiresUnverifiedConfirmation ||
		!strings.Contains(strings.Join(preview.Warnings, " "), "skipped") {
		t.Fatalf("skipped preview = %+v", preview)
	}
	if err := svc.Apply(ctx, req); err == nil {
		t.Fatal("skipped verification applied without confirmation")
	}
}

func TestApplyGuardsDirtyBranchConflictAndBaseChanges(t *testing.T) {
	cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{"test -f result.txt"}}}
	ctx := t.Context()

	t.Run("dirty worktree", func(t *testing.T) {
		svc, dir, _ := applyFixture(t, cfg)
		if err := svc.Reverify(ctx); err != nil {
			t.Fatal(err)
		}
		untracked := filepath.Join(dir, "user-change.txt")
		if err := os.WriteFile(untracked, []byte("keep me"), 0o600); err != nil {
			t.Fatal(err)
		}
		preview, req := applyRequest(svc)
		if preview.CanApply || preview.Code != "dirty_worktree" {
			t.Fatalf("dirty preview = %+v", preview)
		}
		if err := svc.Apply(ctx, req); err == nil {
			t.Fatal("dirty tree applied")
		}
		if data, err := os.ReadFile(untracked); err != nil || string(data) != "keep me" {
			t.Fatalf("user change lost: %q %v", data, err)
		}
	})

	t.Run("wrong branch", func(t *testing.T) {
		svc, dir, branch := applyFixture(t, cfg)
		if err := svc.Reverify(ctx); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "checkout", "-qb", "other")
		preview, req := applyRequest(svc)
		if preview.CanApply || preview.Code != "wrong_branch" {
			t.Fatalf("wrong branch preview = %+v", preview)
		}
		if err := svc.Apply(ctx, req); err == nil {
			t.Fatal("applied on wrong branch")
		}
		if _, err := os.Stat(filepath.Join(dir, "result.txt")); !os.IsNotExist(err) {
			t.Fatal("wrong branch was modified")
		}
		git(t, dir, "checkout", "-q", branch)
	})

	t.Run("merge conflict", func(t *testing.T) {
		svc, dir, _ := applyFixture(t, cfg)
		if err := os.WriteFile(filepath.Join(dir, "result.txt"), []byte("user content\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "result.txt")
		git(t, dir, "commit", "-qm", "user result")
		preview, req := applyRequest(svc)
		if preview.CanApply || preview.Code != "merge_conflict" || len(preview.Conflicts) != 1 || preview.Conflicts[0] != "result.txt" {
			t.Fatalf("conflict preview = %+v", preview)
		}
		if err := svc.Apply(ctx, req); err == nil {
			t.Fatal("conflicting branch applied")
		}
		if err := svc.Reverify(ctx); err == nil {
			t.Fatal("reverify accepted conflicting merge")
		}
		if data, err := os.ReadFile(filepath.Join(dir, "result.txt")); err != nil || string(data) != "user content\n" {
			t.Fatalf("conflict altered user file: %q %v", data, err)
		}
		if status := strings.TrimSpace(mustExecCommand(t, dir, "git", "status", "--porcelain")); status != "" {
			t.Fatalf("conflict left target dirty: %q", status)
		}
	})

	t.Run("base changed prepares a new verified result", func(t *testing.T) {
		svc, dir, _ := applyFixture(t, cfg)
		if err := svc.Reverify(ctx); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "base-change.txt"), []byte("new base\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		git(t, dir, "add", "base-change.txt")
		git(t, dir, "commit", "-qm", "move target base")
		preview, req := applyRequest(svc)
		if preview.CanApply || !preview.NeedsReverification || preview.Code != "needs_reverification" {
			t.Fatalf("stale base preview = %+v", preview)
		}
		if err := svc.Apply(ctx, req); err == nil {
			t.Fatal("stale base applied")
		}
		if err := svc.Reverify(ctx); err != nil {
			t.Fatal(err)
		}
		preview, req = applyRequest(svc)
		if !preview.CanApply || preview.Code != "ready" {
			t.Fatalf("reverified preview = %+v", preview)
		}
		if err := svc.Apply(ctx, req); err != nil {
			t.Fatal(err)
		}
		base, err := os.ReadFile(filepath.Join(dir, "base-change.txt"))
		if err != nil || string(base) != "new base\n" {
			t.Fatalf("new base lost: %q %v", base, err)
		}
		if result, err := os.ReadFile(filepath.Join(dir, "result.txt")); err != nil || string(result) != "verified result\n" {
			t.Fatalf("result missing: %q %v", result, err)
		}
	})
}

func TestApplyDetectsExternalMergeAndConfirmsShas(t *testing.T) {
	cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{"test -f result.txt"}}}
	ctx := t.Context()

	svc, dir, _ := applyFixture(t, cfg)
	if err := svc.Reverify(ctx); err != nil {
		t.Fatal(err)
	}
	preview, req := applyRequest(svc)
	stale := req
	stale.ExpectedTargetSHA = "deadbeef"
	if err := svc.Apply(ctx, stale); err == nil || !strings.Contains(err.Error(), "repository changed") {
		t.Fatalf("stale expected SHA = %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "result.txt")); !os.IsNotExist(err) {
		t.Fatal("stale SHA applied")
	}
	// External merge by the user is detected from Git, not from UI state.
	git(t, dir, "merge", "--no-ff", "--no-gpg-sign", "integration", "-m", "external merge")
	external := svc.Preview(ctx)
	if !external.AlreadyApplied || external.ApplicationStatus != "applied_externally" || external.CanApply {
		t.Fatalf("external preview = %+v", external)
	}
	if err := svc.Apply(ctx, ApplyRequest{RunID: preview.RunID}); err != nil {
		t.Fatal(err)
	}
	recorded := svc.Snapshot().Run
	if recorded.AppliedAt == nil || recorded.AppliedSHA == "" {
		t.Fatalf("external application not recorded: %+v", recorded)
	}
	if again := svc.Preview(ctx); again.ApplicationStatus != "applied" {
		t.Fatalf("application status after recording = %+v", again)
	}
}

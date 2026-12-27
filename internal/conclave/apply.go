package conclave

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/gitx"
	"github.com/texhik/conclave/internal/pathx"
	"github.com/texhik/conclave/internal/verify"
)

type ApplyRequest struct {
	RunID                  string `json:"run_id"`
	ExpectedTargetSHA      string `json:"expected_target_sha"`
	ExpectedIntegrationSHA string `json:"expected_integration_sha"`
	AcceptUnverified       bool   `json:"accept_unverified"`
}

type ApplyPreview struct {
	RunID                          string                       `json:"run_id"`
	Repository                     string                       `json:"repository,omitempty"`
	TargetBranch                   string                       `json:"target_branch,omitempty"`
	TargetSHA                      string                       `json:"target_sha,omitempty"`
	IntegrationBranch              string                       `json:"integration_branch,omitempty"`
	IntegrationSHA                 string                       `json:"integration_sha,omitempty"`
	VerifiedTargetSHA              string                       `json:"verified_target_sha,omitempty"`
	VerifiedIntegrationSHA         string                       `json:"verified_integration_sha,omitempty"`
	VerificationStatus             string                       `json:"verification_status,omitempty"`
	Verification                   *domain.VerificationEvidence `json:"verification,omitempty"`
	VerifiedAt                     *time.Time                   `json:"verified_at,omitempty"`
	Files                          []string                     `json:"files"`
	Conflicts                      []string                     `json:"conflicts"`
	Diff                           string                       `json:"diff,omitempty"`
	CanApply                       bool                         `json:"can_apply"`
	Code                           string                       `json:"code"`
	Reason                         string                       `json:"reason"`
	Warnings                       []string                     `json:"warnings,omitempty"`
	NeedsReverification            bool                         `json:"needs_reverification"`
	RequiresUnverifiedConfirmation bool                         `json:"requires_unverified_confirmation"`
	AlreadyApplied                 bool                         `json:"already_applied"`
	ApplicationStatus              string                       `json:"application_status"`
	AppliedAt                      *time.Time                   `json:"applied_at,omitempty"`
	AppliedSHA                     string                       `json:"applied_sha,omitempty"`
}

func verificationEvidence(res verify.Result) *domain.VerificationEvidence {
	out := &domain.VerificationEvidence{
		Status:          res.Status,
		RequestedChecks: append([]string(nil), res.RequestedChecks...),
		ManualEvidence:  append([]string(nil), res.ManualEvidence...),
	}
	for _, command := range res.Commands {
		out.ExecutedChecks = append(out.ExecutedChecks, domain.VerificationCheck{
			Command: command.Command, ExitCode: command.ExitCode, TimedOut: command.TimedOut, Output: command.Output,
		})
	}
	return out
}

func (s *Service) Preview(ctx context.Context) ApplyPreview {
	s.mu.Lock()
	run := cloneRun(s.run)
	s.mu.Unlock()
	preview := ApplyPreview{Files: []string{}, Conflicts: []string{}, ApplicationStatus: "unknown"}
	if run == nil {
		preview.Code, preview.Reason = "no_run", "no Team run is open"
		return preview
	}
	preview.RunID = run.ID
	preview.Repository = s.cwd
	preview.TargetBranch = run.TargetBranch
	preview.IntegrationBranch = run.IntegrationBranch
	preview.VerifiedTargetSHA = run.IntegrationVerifiedTargetSHA
	preview.VerifiedIntegrationSHA = run.IntegrationVerifiedSHA
	preview.VerificationStatus = run.IntegrationVerifyStatus
	preview.Verification = run.IntegrationVerification
	preview.VerifiedAt = run.VerifiedAt
	preview.AppliedAt = run.AppliedAt
	preview.AppliedSHA = run.AppliedSHA
	blocked := func(code, reason string) ApplyPreview {
		preview.CanApply = false
		preview.Code = code
		preview.Reason = reason
		return preview
	}
	if run.Phase != domain.RunCompleted {
		return blocked("not_completed", fmt.Sprintf("run is not complete (phase: %s)", run.Phase))
	}
	if run.IntegrationBranch == "" {
		return blocked("no_integration", "run has no integration branch")
	}
	if err := s.canFinish(); err != nil {
		return blocked("unresolved_tasks", err.Error())
	}
	repo := gitx.Repo{Dir: s.cwd}
	branch, _ := repo.CurrentBranch(ctx)
	if branch == "HEAD" {
		branch = ""
	}
	if preview.TargetBranch == "" {
		preview.TargetBranch = branch
	}
	targetSHA, _ := targetBranchHead(ctx, repo, run)
	if targetSHA == "" {
		targetSHA, _ = repo.Head(ctx)
	}
	preview.TargetSHA = targetSHA
	integrationSHA, _ := repo.RevParse(ctx, run.IntegrationBranch)
	if integrationSHA == "" && run.IntegrationDir != "" && pathx.Within(s.cwd, run.IntegrationDir) {
		integrationSHA, _ = (gitx.Repo{Dir: run.IntegrationDir}).Head(ctx)
	}
	preview.IntegrationSHA = integrationSHA
	if integrationSHA == "" {
		return blocked("missing_integration", "integration branch is missing")
	}
	if repo.Contains(ctx, integrationSHA) {
		preview.AlreadyApplied = true
		if run.AppliedAt != nil {
			preview.ApplicationStatus = "applied"
		} else {
			preview.ApplicationStatus = "applied_externally"
		}
	} else {
		preview.ApplicationStatus = "not_applied"
	}
	if targetSHA != "" && integrationSHA != "" && run.IntegrationBranch != "" {
		files, conflicts, diff, err := repo.PreviewMerge(ctx, targetSHA, run.IntegrationBranch)
		if err != nil {
			if !preview.AlreadyApplied {
				return blocked("preview_failed", "cannot preview merge: "+err.Error())
			}
		} else {
			preview.Files, preview.Conflicts = files, conflicts
			if preview.Files == nil {
				preview.Files = []string{}
			}
			if preview.Conflicts == nil {
				preview.Conflicts = []string{}
			}
			preview.Diff = clipText(diff, 120000)
		}
	}
	dirty, _ := repo.Dirty(ctx)
	switch {
	case dirty:
		return blocked("dirty_worktree", "workspace has uncommitted changes; commit or stash them before applying")
	case run.TargetBranch != "" && branch != run.TargetBranch:
		return blocked("wrong_branch", fmt.Sprintf("current branch %q is not the target branch %q", branch, run.TargetBranch))
	case preview.AlreadyApplied:
		if preview.ApplicationStatus == "applied_externally" {
			preview.Reason = fmt.Sprintf("the integration branch is already merged into %s (detected from Git)", preview.TargetBranch)
		} else {
			preview.Reason = fmt.Sprintf("the integration branch was already applied to %s", preview.TargetBranch)
		}
		preview.Code = "already_applied"
		return preview
	case len(preview.Conflicts) > 0:
		preview.CanApply = false
		preview.Code = "merge_conflict"
		preview.Reason = "the integration branch conflicts with the current target branch: " + strings.Join(preview.Conflicts, ", ")
		return preview
	case run.IntegrationVerifiedSHA == "" || run.IntegrationVerifiedTargetSHA == "":
		preview.NeedsReverification = true
		return blocked("needs_reverification", "the verified tree SHA is not recorded; reverify the merged result before applying")
	case run.IntegrationVerifiedSHA != integrationSHA || run.IntegrationVerifiedTargetSHA != targetSHA:
		preview.NeedsReverification = true
		return blocked("needs_reverification", "the target or integration SHA changed since verification; reverify the merged result before applying")
	}
	if run.IntegrationVerifyStatus == verify.StatusFailed {
		return blocked("verification_failed", "deterministic verification failed; fix the result or reverify before applying")
	}
	if run.IntegrationVerifyStatus != verify.StatusPassed {
		preview.RequiresUnverifiedConfirmation = true
		status := run.IntegrationVerifyStatus
		if status == "" {
			status = "not recorded"
		}
		preview.Warnings = append(preview.Warnings, "deterministic checks are not passed (status: "+status+"); applying requires explicit unverified confirmation")
	}
	preview.CanApply = true
	preview.Code = "ready"
	preview.Reason = "changes are ready to apply"
	return preview
}

func (s *Service) Reverify(ctx context.Context) error {
	s.mu.Lock()
	run := cloneRun(s.run)
	s.mu.Unlock()
	if run == nil {
		return fmt.Errorf("no Team run is open")
	}
	if run.Phase != domain.RunCompleted {
		return fmt.Errorf("run is not complete (phase: %s)", run.Phase)
	}
	if run.IntegrationBranch == "" {
		return fmt.Errorf("run has no integration branch")
	}
	if err := s.canFinish(); err != nil {
		return err
	}
	repo := gitx.Repo{Dir: s.cwd}
	branch, _ := repo.CurrentBranch(ctx)
	if branch == "HEAD" {
		branch = ""
	}
	if run.TargetBranch != "" && branch != run.TargetBranch {
		return fmt.Errorf("current branch %q is not the target branch %q", branch, run.TargetBranch)
	}
	targetSHA, err := targetBranchHead(ctx, repo, run)
	if err != nil || targetSHA == "" {
		return fmt.Errorf("cannot resolve target branch SHA: %w", err)
	}
	integrationSHA, err := repo.RevParse(ctx, run.IntegrationBranch)
	if err != nil {
		return fmt.Errorf("cannot resolve integration branch SHA: %w", err)
	}
	parent, err := os.MkdirTemp("", "conclave-verify-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(parent)
	dir := filepath.Join(parent, "work")
	if err := repo.WorktreeAddDetached(ctx, dir, targetSHA); err != nil {
		return err
	}
	defer func() {
		_ = repo.WorktreeRemove(context.Background(), dir, true)
		_ = repo.PruneWorktrees(context.Background())
	}()
	worktree := gitx.Repo{Dir: dir}
	now := time.Now()
	if err := worktree.MergeConclave(ctx, run.IntegrationBranch, "conclave: verify merge"); err != nil {
		text := "verification: failed\nmerge could not be prepared: " + err.Error()
		s.mu.Lock()
		if s.run != nil && s.run.ID == run.ID {
			s.run.IntegrationVerifyStatus = verify.StatusFailed
			s.run.IntegrationVerifyOutput = text
			s.run.IntegrationVerification = &domain.VerificationEvidence{Status: verify.StatusFailed}
			s.run.IntegrationVerifiedSHA = integrationSHA
			s.run.IntegrationVerifiedTargetSHA = targetSHA
			s.run.VerifiedAt = &now
		}
		s.mu.Unlock()
		s.save()
		return err
	}
	res := verify.Run(ctx, s.cfg, dir)
	text := verify.Format(res, 12000)
	evidence := verificationEvidence(res)
	s.mu.Lock()
	if s.run != nil && s.run.ID == run.ID {
		s.run.IntegrationVerifyStatus = res.Status
		s.run.IntegrationVerifyOutput = text
		s.run.IntegrationVerification = evidence
		s.run.IntegrationVerifiedSHA = integrationSHA
		s.run.IntegrationVerifiedTargetSHA = targetSHA
		s.run.VerifiedAt = &now
	}
	s.mu.Unlock()
	s.save()
	s.publish("integration.verification", text, map[string]any{"status": res.Status, "target_sha": targetSHA, "integration_sha": integrationSHA})
	if !res.OK() {
		return fmt.Errorf("%s", clipText(text, 2500))
	}
	return nil
}

func (s *Service) Apply(ctx context.Context, req ApplyRequest) error {
	s.mu.Lock()
	run := cloneRun(s.run)
	s.mu.Unlock()
	if run == nil {
		return fmt.Errorf("no Team run is open")
	}
	if req.RunID != "" && req.RunID != run.ID {
		return fmt.Errorf("Team run changed; refresh the preview before applying")
	}
	preview := s.Preview(ctx)
	if preview.RunID == "" {
		return fmt.Errorf("no Team run is open")
	}
	if preview.AlreadyApplied {
		now := time.Now()
		s.mu.Lock()
		if s.run != nil && s.run.ID == preview.RunID {
			if s.run.AppliedAt == nil {
				s.run.AppliedAt = &now
			}
			if s.run.AppliedSHA == "" {
				s.run.AppliedSHA = preview.TargetSHA
			}
		}
		s.mu.Unlock()
		s.save()
		s.publish("run.applied", "Integration branch already applied to "+preview.TargetBranch, map[string]any{
			"run_id": preview.RunID, "branch": preview.IntegrationBranch, "target_branch": preview.TargetBranch, "sha": preview.TargetSHA, "already_applied": true,
		})
		return nil
	}
	if !preview.CanApply {
		message := preview.Reason
		if preview.Code != "" {
			message = preview.Code + ": " + message
		}
		return fmt.Errorf("%s", message)
	}
	if strings.TrimSpace(req.ExpectedTargetSHA) == "" || strings.TrimSpace(req.ExpectedIntegrationSHA) == "" {
		return fmt.Errorf("expected target and integration SHA values are required; refresh the preview before applying")
	}
	if req.ExpectedTargetSHA != preview.TargetSHA || req.ExpectedIntegrationSHA != preview.IntegrationSHA {
		return fmt.Errorf("repository changed since the preview; refresh the preview before applying")
	}
	if preview.RequiresUnverifiedConfirmation && !req.AcceptUnverified {
		return fmt.Errorf("verification status is %q; confirm applying without passed deterministic checks", firstNonEmpty(preview.VerificationStatus, "unverified"))
	}
	repo := gitx.Repo{Dir: s.cwd}
	targetNow, err := repo.Head(ctx)
	if err != nil {
		return err
	}
	integrationNow, err := repo.RevParse(ctx, preview.IntegrationBranch)
	if err != nil {
		return err
	}
	if targetNow != req.ExpectedTargetSHA || integrationNow != req.ExpectedIntegrationSHA {
		return fmt.Errorf("repository changed since the preview; refresh the preview before applying")
	}
	if err := repo.CheckoutMerge(ctx, preview.IntegrationBranch); err != nil {
		return err
	}
	sha, err := repo.Head(ctx)
	if err != nil {
		return fmt.Errorf("applied merge but could not read the resulting SHA: %w", err)
	}
	now := time.Now()
	s.mu.Lock()
	if s.run != nil && s.run.ID == preview.RunID {
		s.run.AppliedAt = &now
		s.run.AppliedSHA = sha
	}
	s.mu.Unlock()
	s.save()
	s.publish("run.applied", "Applied "+preview.IntegrationBranch+" to "+preview.TargetBranch, map[string]any{
		"run_id": preview.RunID, "branch": preview.IntegrationBranch, "target_branch": preview.TargetBranch, "sha": sha,
		"previous_target_sha": preview.TargetSHA,
	})
	return nil
}

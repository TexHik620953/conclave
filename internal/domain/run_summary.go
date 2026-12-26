package domain

import (
	"strings"
	"time"
)

// SummarizeRun builds a stable status summary that does not depend on which
// conversation is currently open in the UI.
func SummarizeRun(run *Run) RunSummary {
	if run == nil {
		return RunSummary{Counts: map[string]int{}, AllowedActions: []string{}}
	}
	counts := map[string]int{"done": 0, "cancelled": 0, "blocked": 0, "review": 0, "failed": 0, "active": 0}
	for _, task := range run.Tasks {
		switch task.Status {
		case TaskDone:
			counts["done"]++
		case TaskCanceled:
			counts["cancelled"]++
		case TaskBlocked:
			counts["blocked"]++
		case TaskReview:
			counts["review"]++
		case TaskFailed:
			counts["failed"]++
		case TaskPending, TaskQueued, TaskRunning, TaskNeedsPlanning:
			counts["active"]++
		}
	}
	goal := run.OriginalGoal
	if goal == "" {
		goal = run.Goal
	}
	verify := map[string]string{"status": run.IntegrationVerifyStatus}
	if run.IntegrationBranch != "" {
		verify["branch"] = run.IntegrationBranch
	}
	if run.IntegrationVerifiedSHA != "" {
		verify["commit"] = run.IntegrationVerifiedSHA
	}
	application := map[string]string{"status": "unknown"}
	if run.AppliedAt != nil {
		application = map[string]string{"status": "applied", "sha": run.AppliedSHA, "at": run.AppliedAt.Format(time.RFC3339)}
	} else if run.Phase != RunCompleted {
		application = map[string]string{"status": "not_applicable"}
	}
	allowed := []string{}
	switch run.Phase {
	case RunApproval:
		allowed = []string{"approve", "cancel"}
	case RunRunning, RunReviewing:
		allowed = []string{"pause", "cancel"}
	case RunPaused:
		allowed = []string{"resume", "cancel"}
	case RunFailed:
		allowed = []string{"retry_review", "cancel"}
	case RunCompleted:
		allowed = []string{"preview_changes", "apply"}
	}
	return RunSummary{
		ID: run.ID, SessionID: run.SessionID, Phase: run.Phase,
		OriginalGoal: strings.TrimSpace(goal), PoolGoal: strings.TrimSpace(run.PoolGoal),
		Counts: counts, Verification: verify,
		Application:    application,
		AllowedActions: allowed,
	}
}

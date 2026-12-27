package domain

import "testing"

func TestSummarizeRunIsIndependentOfCurrentSession(t *testing.T) {
	run := &Run{
		ID: "run_1", SessionID: "ses_other", Phase: RunCompleted, Goal: "goal replacement",
		OriginalGoal: "original goal", PoolGoal: "pool goal",
		IntegrationVerifyStatus: "passed", IntegrationBranch: "conclave/run-1/integration",
		Tasks: []Task{
			{Status: TaskDone}, {Status: TaskDone}, {Status: TaskCanceled},
			{Status: TaskBlocked}, {Status: TaskFailed}, {Status: TaskReview},
		},
	}
	sum := SummarizeRun(run)
	if sum.OriginalGoal != "original goal" || sum.PoolGoal != "pool goal" || sum.SessionID != "ses_other" {
		t.Fatalf("summary = %+v", sum)
	}
	if sum.Counts["done"] != 2 || sum.Counts["cancelled"] != 1 || sum.Counts["blocked"] != 1 || sum.Counts["failed"] != 1 || sum.Counts["review"] != 1 {
		t.Fatalf("counts = %+v", sum.Counts)
	}
	if sum.Verification["status"] != "passed" || sum.Verification["branch"] != "conclave/run-1/integration" {
		t.Fatalf("verification = %+v", sum.Verification)
	}
	if sum.Application["status"] != "unknown" || len(sum.AllowedActions) != 2 || sum.AllowedActions[0] != "preview_changes" {
		t.Fatalf("application/actions = %+v %+v", sum.Application, sum.AllowedActions)
	}
}

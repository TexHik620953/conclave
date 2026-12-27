package harness

import (
	"testing"
	"time"

	"github.com/texhik/conclave/internal/domain"
)

func TestCollectObservationsFromCompletedAndFailedRuns(t *testing.T) {
	start := time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)
	verified := start.Add(9 * time.Second)
	applied := start.Add(11 * time.Second)
	completed := &domain.Run{
		ID: "run_ok", Phase: domain.RunCompleted,
		IntegrationVerifyStatus: "passed",
		CreatedAt:               start, UpdatedAt: start.Add(10 * time.Second),
		VerifiedAt: &verified, AppliedAt: &applied,
		Usage: domain.Usage{Requests: 4},
		Ledger: domain.UsageLedger{ByModel: map[string]domain.UsageRecord{
			"ollama/qwen": {Provider: "ollama", Model: "qwen", Requests: 4},
		}},
		Tasks: []domain.Task{{ID: "T-1", Status: domain.TaskDone, Attempts: 1}},
	}
	retry := &domain.Run{
		ID: "run_retry", Phase: domain.RunCompleted,
		IntegrationVerifyStatus: "passed",
		CreatedAt:               start, UpdatedAt: start.Add(20 * time.Second),
		Tasks: []domain.Task{{ID: "T-2", Status: domain.TaskDone, Attempts: 2}},
	}
	failed := &domain.Run{
		ID: "run_fail", Phase: domain.RunFailed,
		CreatedAt: start, UpdatedAt: start.Add(5 * time.Second),
		Error: "boom",
	}
	obs := CollectObservations([]*domain.Run{completed, retry, failed}, CollectOptions{
		Variant: "B", Scenario: "edit-error",
		ActiveMS: map[string]int64{"run_ok": 7000},
		Requests: map[string]int{"run_ok": 3},
	})
	if len(obs) != 3 {
		t.Fatalf("len = %d", len(obs))
	}
	ok := obs[0]
	if ok.Variant != "B" || ok.Scenario != "edit-error" || ok.Run != 1 {
		t.Fatalf("labels = %+v", ok)
	}
	if !ok.Success || !ok.ChecksPassed || !ok.FirstTryAccepted {
		t.Fatalf("success flags = %+v", ok)
	}
	if ok.DurationMS != 7000 || ok.Requests != 3 || ok.AppliedMS != 2000 {
		t.Fatalf("measures = %+v", ok)
	}
	if ok.ProviderRoute != "ollama/qwen" {
		t.Fatalf("provider route = %q", ok.ProviderRoute)
	}
	if !obs[1].Success || obs[1].FirstTryAccepted || obs[1].DurationMS != 20000 || obs[1].Requests != 0 {
		t.Fatalf("retry = %+v", obs[1])
	}
	if obs[2].Success || obs[2].ChecksPassed || obs[2].FailureReason != "boom" {
		t.Fatalf("failed = %+v", obs[2])
	}
}

package conclave

import (
	"testing"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

func TestPlanPreviewComputesIndependentWidthSlotsAndReviewBoundaries(t *testing.T) {
	plan := &domain.Plan{Tasks: []domain.Task{
		{ID: "A"},
		{ID: "B"},
		{ID: "C", DependsOn: []string{"A"}},
		{ID: "D", DependsOn: []string{"B"}},
		{ID: "E", DependsOn: []string{"C", "D"}},
	}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Instances: 3}, {ID: "verifier", Instances: 2}},
		Limits:  config.Limits{MaxParallel: 4},
	}
	annotatePlanPreview(plan, profile)
	if plan.IndependentBranches != 2 || plan.AvailableSlots != 4 || plan.SequentialReviewStages != 3 || plan.RecommendChat {
		t.Fatalf("preview = %+v", plan)
	}
	single := &domain.Plan{Tasks: []domain.Task{{ID: "A"}}}
	annotatePlanPreview(single, profile)
	if !single.RecommendChat || single.IndependentBranches != 1 {
		t.Fatalf("single preview = %+v", single)
	}
}

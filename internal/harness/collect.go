package harness

import (
	"sort"
	"strings"

	"github.com/texhik/conclave/internal/domain"
)

// CollectOptions labels collected observations and can override run measures
// from usage aggregates (active wall-clock time and request counts).
type CollectOptions struct {
	Variant  string
	Scenario string
	ActiveMS map[string]int64
	Requests map[string]int
}

// CollectObservations converts recorded Team runs into A/B observations.
// This lets live runs be collected from a workspace database and fed to
// Analyze/Markdown without hand-editing JSON.
func CollectObservations(runs []*domain.Run, opts CollectOptions) []Observation {
	variant := strings.TrimSpace(opts.Variant)
	if variant == "" {
		variant = "A"
	}
	scenario := strings.TrimSpace(opts.Scenario)
	if scenario == "" {
		scenario = "live"
	}
	out := make([]Observation, 0, len(runs))
	for i, run := range runs {
		if run == nil {
			continue
		}
		obs := Observation{
			Variant:       variant,
			Scenario:      scenario,
			Run:           i + 1,
			Success:       run.Phase == domain.RunCompleted,
			ChecksPassed:  run.Phase == domain.RunCompleted && run.IntegrationVerifyStatus == "passed",
			ProviderRoute: providerRoute(run),
		}
		obs.Requests = run.Usage.Requests
		if obs.Requests == 0 {
			for _, rec := range run.Ledger.ByModel {
				obs.Requests += rec.Requests
			}
		}
		if n, ok := opts.Requests[run.ID]; ok && n > 0 {
			obs.Requests = n
		}
		if !run.CreatedAt.IsZero() && !run.UpdatedAt.IsZero() && run.UpdatedAt.After(run.CreatedAt) {
			obs.DurationMS = run.UpdatedAt.Sub(run.CreatedAt).Milliseconds()
		}
		if ms, ok := opts.ActiveMS[run.ID]; ok && ms > 0 {
			obs.DurationMS = ms
		}
		if run.AppliedAt != nil {
			if run.VerifiedAt != nil && run.AppliedAt.After(*run.VerifiedAt) {
				obs.AppliedMS = run.AppliedAt.Sub(*run.VerifiedAt).Milliseconds()
			}
		}
		obs.FirstTryAccepted = firstTryAccepted(run)
		if !obs.Success {
			obs.FailureReason = failureReason(run)
		}
		out = append(out, obs)
	}
	return out
}

func providerRoute(run *domain.Run) string {
	if run == nil || len(run.Ledger.ByModel) == 0 {
		return ""
	}
	keys := make([]string, 0, len(run.Ledger.ByModel))
	for key := range run.Ledger.ByModel {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return strings.Join(keys, ",")
}

func firstTryAccepted(run *domain.Run) bool {
	if run == nil || run.Phase != domain.RunCompleted || len(run.Tasks) == 0 {
		return false
	}
	for _, task := range run.Tasks {
		if task.Status != domain.TaskDone || task.Attempts > 1 {
			return false
		}
	}
	return true
}

func failureReason(run *domain.Run) string {
	if run == nil {
		return "unspecified failure"
	}
	if strings.TrimSpace(run.Error) != "" {
		return run.Error
	}
	for _, task := range run.Tasks {
		if task.Status != domain.TaskDone && strings.TrimSpace(task.Error) != "" {
			return task.Error
		}
	}
	if run.IntegrationVerifyStatus == "failed" {
		return "integration verification failed"
	}
	return "unspecified failure"
}

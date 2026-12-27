package conclave

import (
	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

// annotatePlanPreview computes the small, actionable preview shown before plan
// approval: real width of independent branches, available worker slots and the
// number of sequential review boundaries. It never changes permissions or mode.
func annotatePlanPreview(plan *domain.Plan, profile config.Profile) {
	if plan == nil {
		return
	}
	byID := map[string]domain.Task{}
	for _, t := range plan.Tasks {
		byID[t.ID] = t
	}
	depth := map[string]int{}
	var depthOf func(string, map[string]bool) int
	depthOf = func(id string, visiting map[string]bool) int {
		if d, ok := depth[id]; ok {
			return d
		}
		if visiting[id] {
			return 1
		}
		visiting[id] = true
		maxDep := 0
		for _, dep := range byID[id].DependsOn {
			if _, ok := byID[dep]; !ok {
				continue
			}
			if d := depthOf(dep, visiting); d > maxDep {
				maxDep = d
			}
		}
		delete(visiting, id)
		depth[id] = maxDep + 1
		return depth[id]
	}
	layers := map[int]int{}
	for _, t := range plan.Tasks {
		layers[depthOf(t.ID, map[string]bool{})]++
	}
	maxWidth, maxLayer := 0, 0
	for layer, width := range layers {
		if width > maxWidth {
			maxWidth = width
		}
		if layer > maxLayer {
			maxLayer = layer
		}
	}
	slots := 0
	for _, w := range profile.Workers {
		n := w.Instances
		if n <= 0 {
			n = 1
		}
		slots += n
	}
	limit := profile.Limits.MaxParallel
	if limit <= 0 {
		limit = slots
	}
	if limit > 0 && slots > limit {
		slots = limit
	}
	plan.IndependentBranches = maxWidth
	plan.AvailableSlots = slots
	plan.SequentialReviewStages = maxLayer
	plan.RecommendChat = len(plan.Tasks) <= 1 || (len(plan.Tasks) <= 2 && maxWidth <= 1)
}

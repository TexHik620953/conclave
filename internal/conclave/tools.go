package conclave

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/tools"
)

type submitPlanTool struct {
	svc *Service
}

func (t submitPlanTool) Name() string { return "submit_plan" }
func (t submitPlanTool) Spec() llm.Tool {
	return llm.Tool{
		Name: "submit_plan",
		Description: "Submit a pool of isolated worker tasks as a dependency DAG. " +
			"Call this only when the plan is concrete. Task IDs must be unique within the pool.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"goal":        map[string]any{"type": "string"},
				"constraints": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"acceptance":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"tasks": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"id":               map[string]any{"type": "string", "description": "Unique task ID within this plan"},
							"title":            map[string]any{"type": "string"},
							"spec":             map[string]any{"type": "string", "description": "Self-contained task spec with exact files, APIs and existing types to reuse"},
							"complexity":       map[string]any{"type": "integer", "minimum": 1, "maximum": 5},
							"priority":         map[string]any{"type": "integer", "minimum": 1, "maximum": 5},
							"acceptance":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"depends_on":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
							"write_scope":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Files/directories this task may modify; use [] for read-only tasks"},
							"worker":           map[string]any{"type": "string", "description": "Worker profile ID"},
							"kind":             map[string]any{"type": "string", "enum": []string{"work", "research", "epic"}},
							"replaces_task_id": map[string]any{"type": "string", "description": "Failed task in this run that this task replaces; required to cancel a failed requirement"},
							"verification":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Trusted check references: check:<index> or an exact configured verification command. Other notes are manual evidence only."},
						},
						"required": []string{"id", "title", "spec", "worker", "write_scope"},
					},
				},
			},
			"required": []string{"goal", "tasks"},
		},
	}
}
func (t submitPlanTool) Run(ctx context.Context, env tools.Env, args json.RawMessage) (string, error) {
	var plan domain.Plan
	if err := json.Unmarshal(args, &plan); err != nil {
		return "", fmt.Errorf("invalid plan JSON: %w", err)
	}
	if err := t.svc.submitPlan(ctx, plan); err != nil {
		return "", err
	}
	return "Plan accepted and waiting for user approval. STOP now: do not call any more tools and do not submit another plan. Reply with a short summary for the user.", nil
}

type finishRunTool struct {
	svc *Service
}

func (t finishRunTool) Name() string { return "finish_run" }
func (t finishRunTool) Spec() llm.Tool {
	return llm.Tool{
		Name:        "finish_run",
		Description: "Finish the Conclave run when the goal and acceptance criteria are satisfied.",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"summary": map[string]any{"type": "string", "description": "Final summary for the user"},
			},
			"required": []string{"summary"},
		},
	}
}
func (t finishRunTool) Run(ctx context.Context, env tools.Env, args json.RawMessage) (string, error) {
	var in struct {
		Summary string `json:"summary"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return "", err
	}
	if err := t.svc.canFinish(); err != nil {
		return "", fmt.Errorf("%w. Do not call finish_run again now: end your turn and wait for pending or blocked tasks to finish", err)
	}
	t.svc.finish(in.Summary)
	return "Run marked complete. STOP now: do not call any more tools.", nil
}

func sanitize(s string) string {
	s = strings.ToLower(s)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "task"
	}
	return out
}

package web

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/app"
	"github.com/texhik/conclave/internal/conclave"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/tracker"
)

// boardTaskSummary is the compact Board list representation. Heavy task
// content (context, specs, verification output, diffs, logs) stays in
// /api/board/task/detail and /api/board/task/logs.
type boardTaskSummary struct {
	ID                 string               `json:"id"`
	Title              string               `json:"title"`
	Description        string               `json:"description,omitempty"`
	Complexity         int                  `json:"complexity"`
	Priority           int                  `json:"priority"`
	Status             tracker.TaskStatus   `json:"status"`
	Component          string               `json:"component,omitempty"`
	Labels             []string             `json:"labels,omitempty"`
	Epic               string               `json:"epic,omitempty"`
	Kind               string               `json:"kind,omitempty"`
	ParentID           string               `json:"parent_id,omitempty"`
	CreatedBy          string               `json:"created_by"`
	OriginSessionID    string               `json:"origin_session_id,omitempty"`
	Assignee           string               `json:"assignee,omitempty"`
	WorkerID           string               `json:"worker_id,omitempty"`
	RunID              string               `json:"run_id,omitempty"`
	BatchID            string               `json:"batch_id,omitempty"`
	Attempts           int                  `json:"attempts"`
	Revision           int64                `json:"revision"`
	Branch             string               `json:"branch,omitempty"`
	Commit             string               `json:"commit,omitempty"`
	VerifyStatus       string               `json:"verify_status,omitempty"`
	FailureReason      string               `json:"failure_reason,omitempty"`
	FailureAt          *time.Time           `json:"failure_at,omitempty"`
	ClaimOwner         string               `json:"claim_owner,omitempty"`
	ClaimUntil         *time.Time           `json:"claim_until,omitempty"`
	Blockers           []tracker.Blocker    `json:"blockers,omitempty"`
	UpdatedAt          time.Time            `json:"updated_at"`
	CreatedAt          time.Time            `json:"created_at"`
	ReplacesTaskID     string               `json:"replaces_task_id,omitempty"`
	ReplacedByTaskID   string               `json:"replaced_by_task_id,omitempty"`
	CancelReason       string               `json:"cancel_reason,omitempty"`
	AllowedTransitions []tracker.TaskStatus `json:"allowed_transitions,omitempty"`
}

func summarizeBoardTasks(tasks []tracker.Task) []boardTaskSummary {
	replacedBy := map[string]string{}
	for _, task := range tasks {
		if task.ReplacesTaskID != "" {
			replacedBy[task.ReplacesTaskID] = task.ID
		}
	}
	out := make([]boardTaskSummary, 0, len(tasks))
	for _, task := range tasks {
		active := make([]tracker.Blocker, 0, len(task.Blockers))
		for _, blocker := range task.Blockers {
			if blocker.ResolvedAt == nil {
				active = append(active, blocker)
			}
		}
		summary := boardTaskSummary{
			ID: task.ID, Title: task.Title, Description: clipDTO(task.Description, 280),
			Complexity: task.Complexity, Priority: task.Priority, Status: task.Status,
			Component: task.Component, Labels: task.Labels, Epic: task.Epic, Kind: task.Kind,
			ParentID: task.ParentID, CreatedBy: task.CreatedBy, OriginSessionID: task.OriginSessionID,
			Assignee: task.Assignee, WorkerID: task.WorkerID, RunID: task.RunID, BatchID: task.BatchID,
			Attempts: task.Attempts, Revision: task.Revision, Branch: task.Branch, Commit: task.Commit,
			VerifyStatus: task.VerifyStatus, FailureReason: clipDTO(task.FailureReason, 300), FailureAt: task.FailureAt,
			ClaimOwner: task.ClaimOwner, ClaimUntil: task.ClaimUntil, UpdatedAt: task.UpdatedAt, CreatedAt: task.CreatedAt,
			ReplacesTaskID: task.ReplacesTaskID, ReplacedByTaskID: replacedBy[task.ID],
			CancelReason: clipDTO(task.CancelReason, 300), AllowedTransitions: task.AllowedTransitions,
		}
		if len(active) > 0 {
			summary.Blockers = active
		}
		out = append(out, summary)
	}
	return out
}

func clipDTO(text string, max int) string {
	text = strings.TrimSpace(text)
	if len(text) <= max {
		return text
	}
	// Keep truncation valid for UTF-8 text near the cut.
	cut := max
	for cut > 0 && !utf8Start(text[cut]) {
		cut--
	}
	return strings.TrimSpace(text[:cut]) + "…"
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

func stateDTO(st app.State) map[string]any {
	state := map[string]any{}
	raw, _ := json.Marshal(st)
	_ = json.Unmarshal(raw, &state)
	session, _ := state["session"].(map[string]any)
	if session != nil {
		count := len(st.Session.Messages)
		lastID := ""
		if st.Session.Mode == domain.ModeConclave {
			count = len(st.Session.ConclaveMessages)
			if count > 0 {
				lastID = st.Session.ConclaveMessages[count-1].ID
			}
		} else if count > 0 {
			lastID = st.Session.Messages[count-1].ID
		}
		delete(session, "messages")
		delete(session, "conclave_messages")
		session["message_count"] = count
		session["last_message_id"] = lastID
		if !st.Session.UpdatedAt.IsZero() {
			session["session_version"] = st.Session.UpdatedAt.UTC().Format(time.RFC3339Nano)
		}
	}
	return state
}

func snapshotDTO(snap conclave.Snapshot) map[string]any {
	out := map[string]any{}
	raw, _ := json.Marshal(snap)
	_ = json.Unmarshal(raw, &out)
	delete(out, "messages")
	if run, ok := out["run"].(map[string]any); ok {
		lightenRun(run)
	}
	if plan, ok := out["pending_plan"].(map[string]any); ok {
		lightenPlan(plan)
	}
	return out
}

func lightenRun(run map[string]any) {
	for _, key := range []string{
		"plan", "plans", "original_acceptance", "original_constraints", "base_ref", "target_base_sha",
		"integration_worktree", "run_dir", "integration_verify_output", "integration_verification",
		"integration_verified_sha", "integration_verified_target_sha", "verified_at", "usage", "ledger",
	} {
		delete(run, key)
	}
	if tasks, ok := run["tasks"].([]any); ok {
		light := make([]map[string]any, 0, len(tasks))
		for _, raw := range tasks {
			task, _ := raw.(map[string]any)
			if task == nil {
				continue
			}
			light = append(light, lightTask(task))
		}
		run["tasks"] = light
	}
}

func lightenPlan(plan map[string]any) {
	for _, key := range []string{"constraints", "acceptance"} {
		delete(plan, key)
	}
	if tasks, ok := plan["tasks"].([]any); ok {
		light := make([]map[string]any, 0, len(tasks))
		for _, raw := range tasks {
			task, _ := raw.(map[string]any)
			if task == nil {
				continue
			}
			item := lightTask(task)
			// Before approval users need to see the exact edit boundaries.
			// Running and historical tasks still use the compact summary.
			if scope, ok := task["write_scope"]; ok {
				item["write_scope"] = scope
			}
			light = append(light, item)
		}
		plan["tasks"] = light
	}
}

func lightTask(task map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{
		"id", "board_id", "title", "complexity", "priority", "worker", "kind", "status", "attempts",
		"branch", "commit", "verify_status", "replaces_task_id", "cancel_reason", "depends_on",
	} {
		if value, ok := task[key]; ok {
			out[key] = value
		}
	}
	if errText, ok := task["error"].(string); ok && errText != "" {
		out["error"] = clipDTO(errText, 360)
	}
	return out
}

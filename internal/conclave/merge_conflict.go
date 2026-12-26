package conclave

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/gitx"
	"github.com/texhik/conclave/internal/tracker"
)

func conflictFixTitle(boardID string) string {
	return "Resolve integration conflict for " + boardID
}

func (s *Service) mergeApprovedTasks(ctx context.Context) (merged int, conflictFix bool, err error) {
	s.mu.Lock()
	run := cloneRun(s.run)
	s.mu.Unlock()
	if run == nil || run.IntegrationDir == "" {
		return 0, false, nil
	}
	if err := validateRunWorkspacePaths(run, s.cwd); err != nil {
		return 0, false, err
	}
	started := time.Now()
	defer func() {
		if s.usage != nil {
			ended := time.Now()
			outcome := "ok"
			if err != nil {
				outcome = "error"
			}
			_ = s.usage.AddSpan(ctx, domain.MetricSpan{
				Kind: "interval", Name: "merge", RunID: run.ID, SessionID: s.sessionID, StartedAt: started, EndedAt: ended,
				DurationMS: ended.Sub(started).Milliseconds(), Outcome: outcome,
			})
		}
	}()
	integration := gitx.Repo{Dir: run.IntegrationDir}
	hasFix := map[string]bool{}
	for _, existing := range run.Tasks {
		for _, t := range run.Tasks {
			if t.BoardID != "" && existing.Title == conflictFixTitle(t.BoardID) {
				hasFix[t.BoardID] = true
			}
		}
	}
	for _, t := range run.Tasks {
		if t.Status != domain.TaskDone || t.Commit == "" || t.Branch == "" {
			continue
		}
		if hasFix[t.BoardID] {
			continue
		}
		if integration.Contains(ctx, t.Commit) {
			continue
		}
		if err := integration.Merge(ctx, t.Branch, "conclave: merge "+t.ID+" "+t.Title); err != nil {
			if strings.Contains(err.Error(), "CONFLICT") || strings.Contains(err.Error(), "Automatic merge failed") {
				created, herr := s.createConflictFixTask(ctx, run, integration, t, err)
				if herr != nil {
					return merged, conflictFix, fmt.Errorf("merge task %s (%s): %w", t.ID, t.Title, herr)
				}
				if created {
					conflictFix = true
					continue
				}
			}
			return merged, conflictFix, fmt.Errorf("merge task %s (%s): %w", t.ID, t.Title, err)
		}
		merged++
	}
	return merged, conflictFix, nil
}

func (s *Service) createConflictFixTask(ctx context.Context, run *domain.Run, integration gitx.Repo, t domain.Task, mergeErr error) (bool, error) {
	if s.tasks == nil || t.BoardID == "" {
		return false, nil
	}
	title := conflictFixTitle(t.BoardID)
	s.mu.Lock()
	for _, existing := range s.run.Tasks {
		if existing.Title == title && existing.Status != domain.TaskDone && existing.Status != domain.TaskFailed {
			s.mu.Unlock()
			return true, nil
		}
	}
	s.mu.Unlock()
	orig, err := s.tasks.Get(ctx, t.BoardID)
	if err != nil {
		return false, err
	}
	head, err := integration.Head(ctx)
	if err != nil {
		return false, err
	}
	contextText := strings.TrimSpace(orig.Context)
	if contextText != "" {
		contextText += "\n\n"
	}
	contextText += "Integration merge conflict\n"
	contextText += "Original task " + orig.ID + " (" + orig.Title + ") was approved but its branch could not be merged into the integration branch.\n"
	contextText += "Reapply its changes on the current integration base, resolve conflicts, run tests, and finish.\n"
	contextText += "Merge error:\n" + clipText(mergeErr.Error(), 3000) + "\n"
	if strings.TrimSpace(orig.Description) != "" {
		contextText += "\nOriginal task description:\n" + clipText(orig.Description, 3000) + "\n"
	}
	if orig.Commit != "" {
		if files, ferr := integration.DiffFiles(ctx, orig.BaseCommit, orig.Commit); ferr == nil && len(files) > 0 {
			contextText += "Original changed files: " + strings.Join(files, ", ") + "\n"
		}
		if patch, perr := integration.DiffPatch(ctx, orig.BaseCommit, orig.Commit); perr == nil && strings.TrimSpace(patch) != "" {
			contextText += "Original change diff (for reference):\n" + clipText(patch, 6000) + "\n"
		}
	}
	acceptance := append([]string(nil), orig.Acceptance...)
	if len(acceptance) == 0 {
		acceptance = append(acceptance, "Changes from "+orig.ID+" are integrated into the current integration branch without conflicts")
	} else {
		acceptance = append(acceptance, "Changes are integrated into the current integration branch without conflicts")
	}
	scope := append([]string(nil), orig.WriteScope...)
	fix, err := s.tasks.Create(ctx, tracker.CreateInput{
		Title:       title,
		Description: "The approved task " + orig.ID + " (" + orig.Title + ") conflicted with the integration branch. Reapply its changes on top of the current integration base, resolve all conflicts, verify tests, and leave the result committed.",
		Context:     contextText, Complexity: orig.Complexity, Priority: maxInt(orig.Priority, 4),
		Status: tracker.StatusReady, Kind: "work", WriteScope: scope, Acceptance: acceptance,
		WorkerID: orig.WorkerID, CreatedBy: "conclave", OriginSessionID: s.sessionID,
		RunID: run.ID, BatchID: run.ID, BaseCommit: head,
	}, "conclave")
	if err != nil {
		return false, err
	}
	_, _ = s.tasks.AddComment(ctx, orig.ID, "conclave", "Integration merge conflict; created fix task "+fix.ID)
	s.mu.Lock()
	if s.run != nil {
		s.run.Tasks = append(s.run.Tasks, domain.Task{
			ID: fix.ID, BoardID: fix.ID, Title: fix.Title, Spec: fix.Description,
			Complexity: fix.Complexity, Priority: fix.Priority, Kind: fix.Kind,
			WorkerID: fix.WorkerID, Status: domain.TaskPending,
		})
	}
	s.mu.Unlock()
	s.save()
	s.publish("merge.conflict", mergeErr.Error(), map[string]any{"task_id": t.ID, "fix_task_id": fix.ID})
	return true, nil
}

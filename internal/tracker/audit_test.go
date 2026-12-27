package tracker

import (
	"path/filepath"
	"testing"

	"github.com/texhik/conclave/internal/store"
)

func TestAuditDetectsPendingDiscrepancies(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "db.sqlite")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tr, err := New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	review, err := tr.Create(ctx, CreateInput{Title: "review", Status: StatusReview}, "user")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ id, content, created string }{
		{"r1", "older", "2026-01-01T00:00:00Z"},
		{"r2", "newer", "2026-01-02T00:00:00Z"},
	} {
		if _, err := tr.db.Exec(`INSERT INTO task_results(id,task_id,attempt_id,attempt_no,content,verdict,created_at)
			VALUES (?,?,?,1,?,'pending',?)`, row.id, review.ID, "att", row.content, row.created); err != nil {
			t.Fatal(err)
		}
	}
	cancelled, err := tr.Create(ctx, CreateInput{Title: "cancelled", Status: StatusReview}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`UPDATE tracker_tasks SET status='cancelled' WHERE id=?`, cancelled.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.db.Exec(`INSERT INTO task_results(id,task_id,attempt_id,attempt_no,content,verdict,created_at)
		VALUES ('r3',?,'att',1,'stale','pending','2026-01-01T00:00:00Z')`, cancelled.ID); err != nil {
		t.Fatal(err)
	}
	issues, err := tr.Audit(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(issues) < 2 {
		t.Fatalf("audit missed discrepancies: %#v", issues)
	}
	// Audit is read-only: it reports problems without mutating results.
	results, err := tr.Results(ctx, review.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 2 {
		t.Fatalf("audit changed results: %#v", results)
	}
}

package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/domain"
)

func TestBackupDatabaseCapturesWALAndRestoresReadableCopy(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "source.db")
	st, err := Open(src)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	now := time.Now()
	sess := &domain.Session{
		ID: "ses_backup", Title: "Backup fixture", Cwd: dir, Mode: domain.ModeBuild,
		Model: "fake/model", Effort: "medium", Messages: []domain.Message{{ID: "m1", Role: domain.RoleUser, Content: "hello"}},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.SaveSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveRun(ctx, &domain.Run{ID: "run_backup", SessionID: sess.ID, Phase: domain.RunCompleted, CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	// Leave the source open with committed WAL content, then snapshot it.
	dest := filepath.Join(dir, "backup", "snapshot.db")
	summary, err := BackupDatabase(ctx, src, dest)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Sessions != 1 || summary.Runs != 1 || summary.Source != src || summary.Path != dest {
		t.Fatalf("summary = %+v", summary)
	}
	if _, err := BackupDatabase(ctx, src, dest); err == nil {
		t.Fatal("backup overwrote an existing destination")
	}
	if _, err := BackupDatabase(ctx, src, src); err == nil {
		t.Fatal("backup destination was allowed to equal the source")
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	restored, err := Open(dest)
	if err != nil {
		t.Fatalf("open restored copy: %v", err)
	}
	defer restored.Close()
	got, err := restored.LoadSession(ctx, sess.ID)
	if err != nil || got.Title != sess.Title || len(got.Messages) != 1 || got.Messages[0].Content != "hello" {
		t.Fatalf("restored session = %+v, %v", got, err)
	}
}

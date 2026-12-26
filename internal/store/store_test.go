package store

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/domain"
)

func BenchmarkChatHistory(b *testing.B) {
	s, err := Open(filepath.Join(b.TempDir(), "history.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer s.Close()
	sess := &domain.Session{Mode: domain.ModeBuild, Messages: []domain.Message{
		{Role: domain.RoleUser, Content: strings.Repeat("x", 64*1024)},
	}}
	for i := 0; i < 100; i++ {
		sess.ID = fmt.Sprint(i)
		if err := s.SaveSession(b.Context(), sess); err != nil {
			b.Fatal(err)
		}
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if rows, err := s.ListSessions(b.Context(), 100); err != nil || len(rows) != 100 || !rows[0].HasChat {
			b.Fatal(err)
		}
	}
}

func TestSessionAndRunRoundTrip(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	sess := &domain.Session{
		ID: "ses_1", Title: "test", Cwd: "/tmp", Mode: domain.ModeBuild,
		Model: "p/m", Effort: "medium", CreatedAt: time.Now(),
		Messages: []domain.Message{{Role: domain.RoleUser, Content: "hi"}},
	}
	if err := s.SaveSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	got, err := s.LoadSession(ctx, "ses_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 1 || got.Messages[0].Content != "hi" {
		t.Fatalf("messages: %#v", got.Messages)
	}
	titles, err := s.SessionTitles(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if titles["ses_1"] != "test" {
		t.Fatalf("session titles = %#v", titles)
	}
	run := &domain.Run{ID: "run_1", SessionID: "ses_1", Phase: domain.RunPlanning, CreatedAt: time.Now()}
	if err := s.SaveRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	gotRun, err := s.LatestRun(ctx, "ses_1")
	if err != nil {
		t.Fatal(err)
	}
	if gotRun.ID != "run_1" {
		t.Fatalf("run id: %s", gotRun.ID)
	}
}

func TestLegacyImportPreservesLocalEditsAndDeletions(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	path := filepath.Join(root, "legacy.db")
	t.Setenv("CONCLAVE_DB", path)
	legacy, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer legacy.Close()
	local, err := Open(filepath.Join(root, "local.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer local.Close()
	for _, id := range []string{"edited", "deleted"} {
		if err := legacy.SaveSession(ctx, &domain.Session{ID: id, Cwd: root, Title: "old"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := local.SaveSession(ctx, &domain.Session{ID: "edited", Cwd: root, Title: "local"}); err != nil {
		t.Fatal(err)
	}
	if n, err := local.ImportLegacy(ctx, root); err != nil || n != 1 {
		t.Fatalf("first import: %d %v", n, err)
	}
	if err := local.DeleteSession(ctx, "deleted"); err != nil {
		t.Fatal(err)
	}
	if n, err := local.ImportLegacy(ctx, root); err != nil || n != 0 {
		t.Fatalf("repeat import: %d %v", n, err)
	}
	rows, err := local.ListSessions(ctx, 10)
	if err != nil || len(rows) != 1 || rows[0].Title != "local" {
		t.Fatalf("local history: %+v %v", rows, err)
	}
}

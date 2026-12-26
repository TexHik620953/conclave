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
		if rows, err := s.ListSessions(b.Context(), 100); err != nil || len(rows) != 100 || rows[0].Mode != domain.ModeBuild {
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

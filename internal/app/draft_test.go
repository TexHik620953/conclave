package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/store"
)

func TestEmptyDraftIsNotPersisted(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(filepath.Join(t.TempDir(), "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	now := time.Now()
	sess := &domain.Session{
		ID: "ses_draft", Title: "New session", Cwd: t.TempDir(),
		Mode: domain.ModeBuild, Model: "ollama/qwen3.5", Effort: "medium",
		CreatedAt: now, UpdatedAt: now,
	}
	cfg := &config.Config{Providers: map[string]config.Provider{
		"ollama": {Models: map[string]config.Model{"qwen3.5": {}}},
	}}
	a := &App{
		store: st, session: sess, bus: event.New(), cwd: sess.Cwd, cfg: cfg,
		profile: config.Profile{Agent: config.AgentConfig{Model: sess.Model, Effort: "medium"}},
	}
	count := func() int {
		t.Helper()
		list, err := st.ListSessions(ctx, 50)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}

	if err := a.persist(ctx); err != nil {
		t.Fatal(err)
	}
	if got := count(); got != 0 {
		t.Fatalf("empty draft persisted: %d sessions", got)
	}

	// Renaming an active draft updates the live session without creating a row.
	if err := a.RenameSession(ctx, sess.ID, "Draft notes"); err != nil {
		t.Fatal(err)
	}
	if a.session.Title != "Draft notes" {
		t.Fatalf("draft title = %q", a.session.Title)
	}
	if got := count(); got != 0 {
		t.Fatalf("renaming a draft persisted it: %d sessions", got)
	}

	// The first message turns the draft into a real history item.
	sess.PlanOnly = true
	sess.Effort = "high"
	sess.Messages = append(sess.Messages, domain.Message{
		ID: "msg_1", Role: domain.RoleUser, Content: "hello", CreatedAt: now,
	})
	if err := a.persist(ctx); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListSessions(ctx, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != sess.ID || list[0].Title != "Draft notes" {
		t.Fatalf("saved sessions = %+v", list)
	}

	// Deleting the active chat leaves a fresh unsaved draft behind.
	if err := a.DeleteSession(ctx, sess.ID); err != nil {
		t.Fatal(err)
	}
	if a.session == nil || a.session.ID == sess.ID || len(a.session.Messages) != 0 {
		t.Fatalf("replacement session = %+v", a.session)
	}
	if a.session.Model != "ollama/qwen3.5" || a.session.Effort != "high" || !a.session.PlanOnly {
		t.Fatalf("replacement draft lost settings: %+v", a.session)
	}
	if got := count(); got != 0 {
		t.Fatalf("deleting the active chat created an empty row: %d sessions", got)
	}

	// New chat on an untouched draft keeps the very same draft.
	draftID := a.session.ID
	for i := 0; i < 2; i++ {
		if err := a.NewConversation(); err != nil {
			t.Fatal(err)
		}
		if a.session.ID != draftID {
			t.Fatalf("new chat replaced an untouched draft: %s -> %s", draftID, a.session.ID)
		}
	}
	if got := count(); got != 0 {
		t.Fatalf("new conversation persisted an empty row: %d sessions", got)
	}

	// Once the draft has content, New chat starts a fresh session and keeps settings.
	a.session.Messages = append(a.session.Messages, domain.Message{
		ID: "msg_2", Role: domain.RoleUser, Content: "second", CreatedAt: now,
	})
	if err := a.NewConversation(); err != nil {
		t.Fatal(err)
	}
	if a.session.ID == draftID {
		t.Fatal("new chat reused a non-empty session")
	}
	if a.session.Model != "ollama/qwen3.5" || a.session.Effort != "high" || !a.session.PlanOnly {
		t.Fatalf("new conversation lost settings: %+v", a.session)
	}
	if got := count(); got != 0 {
		t.Fatalf("new conversation persisted an empty row: %d sessions", got)
	}
}

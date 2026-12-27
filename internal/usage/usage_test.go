package usage

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/store"
)

func TestAggregatesByModelAndSession(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := New(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	base := time.Date(2026, 1, 2, 3, 0, 0, 0, time.UTC)
	_ = u.Add(ctx, Record{SessionID: "s1", TaskID: "T-1", Provider: "p", Model: "m", Source: "worker", InputTokens: 100, OutputTokens: 10, CachedTokens: 20, ReasoningTokens: 4, Requests: 1, LastContext: 100, ContextWindow: 1000, CreatedAt: base})
	_ = u.Add(ctx, Record{SessionID: "s1", TaskID: "T-2", Provider: "p", Model: "m", Source: "chat", InputTokens: 50, OutputTokens: 5, Requests: 1, LastContext: 50, ContextWindow: 1000, CreatedAt: base.Add(time.Minute)})
	_ = u.Add(ctx, Record{SessionID: "s2", Provider: "p", Model: "m", Source: "chat", InputTokens: 25, OutputTokens: 2, Requests: 1, LastContext: 25, ContextWindow: 2000, CreatedAt: base.Add(2 * time.Minute)})
	models, err := u.ByModel(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].InputTokens != 175 || models[0].Sessions != 2 || models[0].Tasks != 2 || models[0].CachedTokens != 20 || models[0].Reasoning != 4 {
		t.Fatalf("models = %#v", models)
	}
	if models[0].LastContext != 25 || models[0].ContextWindow != 2000 {
		t.Fatalf("latest context not used: %#v", models[0])
	}
	sessions, err := u.BySession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 || sessions[0].SessionID != "s2" || sessions[1].SessionID != "s1" {
		t.Fatalf("sessions not ordered by recency: %#v", sessions)
	}
	s1 := sessions[1]
	if s1.InputTokens != 150 || s1.CachedTokens != 20 || s1.ReasoningTokens != 4 || len(s1.TaskIDs) != 2 || len(s1.Models) != 1 {
		t.Fatalf("session aggregate = %#v", s1)
	}
	if !sessions[0].LastUsedAt.Equal(base.Add(2 * time.Minute)) {
		t.Fatalf("last used = %s", sessions[0].LastUsedAt)
	}
	since := base.Add(time.Minute)
	models, err = u.ByModelSince(ctx, since)
	if err != nil || len(models) != 1 || models[0].InputTokens != 75 || models[0].Tasks != 1 {
		t.Fatalf("model period: %+v %v", models, err)
	}
	sessions, err = u.BySessionSince(ctx, since)
	if err != nil || len(sessions) != 2 || len(sessions[1].TaskIDs) != 1 || sessions[1].TaskIDs[0] != "T-2" || sessions[1].InputTokens != 50 {
		t.Fatalf("session period: %+v %v", sessions, err)
	}
}

func TestAggregatesIgnoreEmptySessionAndTaskCounts(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := New(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	base := time.Date(2026, 2, 3, 4, 0, 0, 0, time.UTC)
	_ = u.Add(ctx, Record{SessionID: "s1", TaskID: "T-1", Provider: "p", Model: "m", Source: "chat", InputTokens: 100, OutputTokens: 10, Requests: 1, LastContext: 100, ContextWindow: 1000, CreatedAt: base})
	_ = u.Add(ctx, Record{SessionID: "s1", TaskID: "T-2", Provider: "p", Model: "m", Source: "chat", InputTokens: 50, OutputTokens: 5, Requests: 1, LastContext: 50, ContextWindow: 1000, CreatedAt: base.Add(time.Minute)})
	_ = u.Add(ctx, Record{SessionID: "", TaskID: "T-1", Provider: "p", Model: "m", Source: "worker", InputTokens: 25, OutputTokens: 2, Requests: 1, LastContext: 25, ContextWindow: 2000, CreatedAt: base.Add(2 * time.Minute)})

	models, err := u.ByModel(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].Sessions != 1 || models[0].Tasks != 2 {
		t.Fatalf("empty ids counted: %#v", models)
	}
	sessions, err := u.BySession(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(sessions) != 2 {
		t.Fatalf("sessions = %#v", sessions)
	}
	var queue SessionAgg
	for _, session := range sessions {
		if session.SessionID == "" {
			queue = session
		}
	}
	if len(queue.TaskIDs) != 1 || queue.TaskIDs[0] != "T-1" || queue.InputTokens != 25 {
		t.Fatalf("queue aggregate = %#v", queue)
	}
	tasks, err := u.ByTask(ctx, "T-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 1 || tasks[0].InputTokens != 125 || tasks[0].OutputTokens != 12 {
		t.Fatalf("task aggregate = %#v", tasks)
	}
}

func TestDeleteSessionRemovesUsage(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := New(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := u.Add(ctx, Record{SessionID: "ses_gone", Provider: "p", Model: "m", Source: "chat", InputTokens: 10, OutputTokens: 2, Requests: 1}); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSession(ctx, "ses_gone"); err != nil {
		t.Fatal(err)
	}
	models, err := u.ByModel(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 0 {
		t.Fatalf("usage survived deleted session: %#v", models)
	}
}

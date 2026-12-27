package app

import (
	"testing"

	"github.com/texhik/conclave/internal/domain"
)

func TestConversationNavigation(t *testing.T) {
	a := newChatTestApp(t, textReply("answer"))
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	chat := a.ActiveSessionID()
	must(a.SetPlanOnly(true))
	must(a.OpenConversation(ctx, "", domain.ModeConclave, false))
	team := a.ActiveSessionID()
	if team == chat {
		t.Fatal("Team reused Chat's ID")
	}
	must(a.OpenConversation(ctx, "", domain.ModeBuild, false))
	if a.ActiveSessionID() != chat || !a.State().Session.PlanOnly {
		t.Fatal("lost Chat draft or permissions")
	}
	must(a.OpenConversation(ctx, "", domain.ModeConclave, false))
	if a.ActiveSessionID() != team {
		t.Fatal("lost Team draft")
	}
	list, err := a.Sessions(ctx)
	must(err)
	if len(list) != 0 {
		t.Fatal("navigation persisted empty drafts")
	}
	must(a.Send(ctx, "Team goal"))
	saved, err := a.store.LoadSession(ctx, team)
	must(err)
	for _, s := range []*domain.Session{a.State().Session, saved} {
		if s.Title != "Team goal" || len(s.ConclaveMessages) != 2 || len(s.Messages) != 0 {
			t.Fatalf("team transcript: %+v", s)
		}
	}
	must(a.OpenConversation(ctx, "", domain.ModeBuild, false))
	must(a.Send(ctx, "Chat prompt"))
	if err := a.SendTo(ctx, "stale message", team, domain.ModeConclave); err == nil {
		t.Fatal("accepted a message from a stale browser tab")
	}
	if err := a.OpenConversation(ctx, chat, domain.ModeConclave, false); err == nil {
		t.Fatal("converted Chat via stale URL")
	}
	if err := a.OpenConversation(ctx, "missing", domain.ModeConclave, false); err == nil {
		t.Fatal("missing session opened")
	}
	if a.ActiveSessionID() != chat || a.State().Session.Mode != domain.ModeBuild {
		t.Fatal("stale URL changed the active conversation")
	}
	must(a.OpenConversation(ctx, "", domain.ModeConclave, false))
	if a.ActiveSessionID() != team || len(a.State().Session.ConclaveMessages) != 2 {
		t.Fatal("lost team history on return")
	}
	must(a.Fork(ctx, 1))
	if len(a.State().Session.ConclaveMessages) != 1 || a.ActiveSessionID() == team {
		t.Fatal("fork did not load selected transcript")
	}
	must(a.OpenConversation(ctx, team, domain.ModeConclave, false))
	must(a.RenameSession(ctx, team, "Renamed team"))
	must(a.OpenConversation(ctx, "", domain.ModeBuild, false))
	if a.ActiveSessionID() != chat || len(a.State().Session.Messages) != 2 {
		t.Fatal("lost original chat")
	}
	list, err = a.Sessions(ctx)
	must(err)
	if len(list) != 3 {
		t.Fatalf("history: %+v", list)
	}
	for _, row := range list {
		if row.Mode != domain.ModeBuild && row.Mode != domain.ModeConclave {
			t.Fatalf("wrong conversation mode: %+v", row)
		}
	}
}

func TestTeamSourceAndPendingPlanSurviveNavigation(t *testing.T) {
	a := newChatTestApp(t, textReply("answer"))
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(a.Send(ctx, "Start in Chat"))
	chat := a.ActiveSessionID()
	must(a.NewTeamDraft(ctx, chat))
	team := a.ActiveSessionID()
	must(a.Send(ctx, "Implement the plan"))
	must(a.OpenConversation(ctx, chat, domain.ModeBuild, false))
	run := &domain.Run{ID: "test-run", SessionID: team, Phase: domain.RunApproval, Goal: "Ship", Plan: &domain.Plan{Goal: "Ship"}}
	must(a.store.SaveRun(ctx, run))
	runs, err := a.BoardRuns(ctx)
	must(err)
	if len(runs) != 1 || runs[0].SessionID != team || runs[0].ID != run.ID {
		t.Fatalf("missing team plan: %+v", runs)
	}
	// Simulate resuming with no remembered tab.
	a.previous = nil
	must(a.OpenConversation(ctx, "", domain.ModeConclave, false))
	if a.ActiveSessionID() != team || a.State().Session.SourceSessionID != chat || a.Conclave().Snapshot().PendingPlan == nil {
		t.Fatal("lost the pending plan or its source chat")
	}
}

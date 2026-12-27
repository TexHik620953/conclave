package questions

import (
	"context"
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tools"
	"github.com/texhik/conclave/internal/tracker"
)

func questionServices(t *testing.T) (*Service, *tracker.Service) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tr, err := tracker.New(st.DB(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	q, err := New(st.DB(), tr, event.New())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(q.bus.Close)
	return q, tr
}

func TestAutonomousQuestionBlocksAndUnblocksTask(t *testing.T) {
	ctx := t.Context()
	q, tr := questionServices(t)
	task, err := tr.Create(ctx, tracker.CreateInput{Title: "q", Complexity: 2, Status: tracker.StatusReady, CreatedBy: "worker"}, "worker")
	if err != nil {
		t.Fatal(err)
	}
	set, err := q.Create(ctx, Set{TaskID: task.ID, Title: "Need decision", Category: "decision", Questions: []Question{{ID: "q1", Text: "Which?", Type: "single", Required: true, Options: []Option{{ID: "a", Label: "A"}}}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	got, err := tr.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != tracker.StatusBlocked {
		t.Fatalf("status = %s", got.Status)
	}
	_, err = q.Answer(ctx, set.ID, map[string]Question{"q1": {ID: "q1", Selected: []string{"a"}}}, "human")
	if err != nil {
		t.Fatal(err)
	}
	got, err = tr.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != tracker.StatusReady {
		t.Fatalf("after answer status = %s", got.Status)
	}
	answered, err := q.Get(ctx, set.ID)
	if err != nil {
		t.Fatal(err)
	}
	if answered.Status != "answered" || answered.AnsweredBy != "human" {
		t.Fatalf("answer metadata = status %s by %q", answered.Status, answered.AnsweredBy)
	}
}

func TestInteractiveQuestionsStayOutOfProjectBoard(t *testing.T) {
	ctx := t.Context()
	q, tr := questionServices(t)
	interactive, err := q.Create(ctx, Set{
		SessionID: "ses_1", AgentID: "main", Title: "Fruit?",
		Questions: []Question{{ID: "q1", Text: "Fruit?", Type: "single", Required: true, Options: []Option{{ID: "a", Label: "Apple"}}}},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	if interactive.Status != "pending_answer" {
		t.Fatalf("interactive status = %q", interactive.Status)
	}
	all, _ := q.List(ctx, "")
	if len(all) != 1 || all[0].ID != interactive.ID {
		t.Fatalf("all questions = %+v", all)
	}
	if board, _ := q.ListAutonomous(ctx, ""); len(board) != 0 {
		t.Fatalf("interactive question leaked into Questions: %+v", board)
	}
	if n, _ := q.Count(ctx); n != 0 {
		t.Fatalf("interactive question counted on Questions badge: %d", n)
	}
	pending, err := q.PendingForSession(ctx, "ses_1")
	if err != nil || pending == nil || pending.ID != interactive.ID {
		t.Fatalf("pending question = %+v, err %v", pending, err)
	}
	if other, _ := q.PendingForSession(ctx, "ses_2"); other != nil {
		t.Fatalf("pending question leaked to another session: %+v", other)
	}
	if _, err := q.Answer(ctx, interactive.ID, map[string]Question{"q1": {ID: "q1", Selected: []string{"a"}}}, "human"); err != nil {
		t.Fatal(err)
	}
	if pending, _ := q.PendingForSession(ctx, "ses_1"); pending != nil {
		t.Fatalf("answered question still pending: %+v", pending)
	}

	task, err := tr.Create(ctx, tracker.CreateInput{Title: "task", Complexity: 2, Status: tracker.StatusReady, CreatedBy: "worker"}, "worker")
	if err != nil {
		t.Fatal(err)
	}
	autonomous, err := q.Create(ctx, Set{
		SessionID: "board", TaskID: task.ID, AgentID: "worker", Title: "Need decision",
		Questions: []Question{{ID: "q1", Text: "Which?", Type: "single", Required: true, Options: []Option{{ID: "a", Label: "A"}}}},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	board, _ := q.ListAutonomous(ctx, "")
	if len(board) != 1 || board[0].ID != autonomous.ID {
		t.Fatalf("autonomous questions = %+v", board)
	}
	if n, _ := q.Count(ctx); n != 1 {
		t.Fatalf("autonomous question count = %d", n)
	}
}

func TestQuestionValidation(t *testing.T) {
	ctx := t.Context()
	q, _ := questionServices(t)
	for name, questions := range map[string][]Question{
		"empty":         {},
		"no text":       {{ID: "q1", Type: "text"}},
		"unknown type":  {{ID: "q1", Text: "Q?", Type: "freetext"}},
		"no options":    {{ID: "q1", Text: "Q?", Type: "single"}},
		"duplicate opt": {{ID: "q1", Text: "Q?", Type: "single", Options: []Option{{ID: "a", Label: "A"}, {ID: "a", Label: "B"}}}},
		"duplicate q":   {{ID: "q1", Text: "Q1?", Type: "text"}, {ID: "q1", Text: "Q2?", Type: "text"}},
		"text options":  {{ID: "q1", Text: "Q?", Type: "text", Options: []Option{{ID: "a", Label: "A"}}}},
	} {
		if _, err := q.Create(ctx, Set{Title: name, Questions: questions}, false); err == nil {
			t.Fatalf("%s question set was accepted", name)
		}
	}
	set, err := q.Create(ctx, Set{
		TaskID: "task-validation", Title: "Validate", Questions: []Question{
			{ID: "single", Text: "Pick one?", Type: "single", Required: true, Options: []Option{{ID: "a", Label: "A"}, {ID: "b", Label: "B"}}},
			{ID: "text", Text: "Why?", Type: "text", Required: true},
		},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := q.Answer(ctx, set.ID, map[string]Question{"single": {Selected: []string{"a"}}}, "human"); err == nil {
		t.Fatal("missing required text accepted")
	}
	if _, err := q.Answer(ctx, set.ID, map[string]Question{
		"single": {Selected: []string{"missing"}}, "text": {CustomText: "ok"},
	}, "human"); err == nil {
		t.Fatal("unknown option accepted")
	}
	if _, err := q.Answer(ctx, set.ID, map[string]Question{
		"single": {Selected: []string{"a", "b"}}, "text": {CustomText: "ok"},
	}, "human"); err == nil {
		t.Fatal("multiple selected options on single question accepted")
	}
	if _, err := q.Answer(ctx, set.ID, map[string]Question{
		"single": {Selected: []string{"a"}, CustomText: "extra"}, "text": {CustomText: "ok"},
	}, "human"); err == nil {
		t.Fatal("custom answer on disallowed question accepted")
	}
	if _, err := q.Answer(ctx, set.ID, map[string]Question{
		"single": {Selected: []string{"a"}}, "text": {CustomText: "ok"}, "unknown": {},
	}, "human"); err == nil {
		t.Fatal("unknown question id accepted")
	}
	answered, err := q.Answer(ctx, set.ID, map[string]Question{
		"single": {Selected: []string{"a"}}, "text": {CustomText: "because"},
	}, "human")
	if err != nil || answered.Status != "answered" {
		t.Fatalf("valid answer = %#v, err %v", answered, err)
	}
	if _, err := q.Answer(ctx, set.ID, map[string]Question{
		"single": {Selected: []string{"b"}}, "text": {CustomText: "again"},
	}, "human"); err == nil {
		t.Fatal("answered question was overwritten")
	}
	listed, err := q.List(ctx, "")
	if err != nil || len(listed) != 1 || listed[0].Status != "answered" || len(listed[0].Questions) != 2 || listed[0].Questions[1].CustomText != "because" {
		t.Fatalf("listed sets = %#v, err %v", listed, err)
	}
}

func TestAnswerArrivesBeforeAskToolWaits(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	q, _ := questionServices(t)
	set, err := q.Create(ctx, Set{Questions: []Question{{ID: "name", Text: "Name?", Type: "text"}}}, false)
	if err != nil {
		t.Fatal(err)
	}
	// question.created can reach the UI before the tool calls Wait.
	if _, err := q.Answer(ctx, set.ID, map[string]Question{"name": {CustomText: " Ada "}}, "human"); err != nil {
		t.Fatal(err)
	}
	got, err := q.Wait(ctx, set)
	if err != nil || got.Answers["name"].CustomText != "Ada" || got.AnsweredBy != "human" {
		t.Fatalf("early answer = %+v, err %v", got, err)
	}
}

func TestAskToolCleansUpInteractiveQuestionAfterAnswer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	q, _ := questionServices(t)
	events, unsubscribe := q.bus.Subscribe()
	defer unsubscribe()
	args := json.RawMessage(`{"title":"Fruit?","questions":[{"id":"q1","text":"Fruit?","type":"single","required":true,"options":[{"id":"a","label":"Apple"},{"id":"b","label":"Banana"}]}]}`)
	done := make(chan error, 1)
	go func() {
		_, err := (AskTool{Svc: q}).Run(ctx, tools.Env{SessionID: "ses_1", AgentID: "main"}, args)
		done <- err
	}()
	var set Set
	select {
	case ev := <-events:
		set = ev.Payload.(Set)
	case <-ctx.Done():
		t.Fatal("ask_user did not create an interactive question")
	}
	if _, err := q.Answer(ctx, set.ID, map[string]Question{"q1": {ID: "q1", Selected: []string{"a"}}}, "human"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("ask_user did not resume after the answer")
	}
	if sets, _ := q.List(ctx, ""); len(sets) != 0 {
		t.Fatalf("interactive question left behind after answer: %+v", sets)
	}
}

package harness

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/agent"
	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tools"
	"github.com/texhik/conclave/internal/tracker"
)

func TestScriptedClientAndFakeClockAreDeterministic(t *testing.T) {
	clock := NewFakeClock(time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC))
	client := NewScriptedClient(clock,
		RecordedStep{Events: []llm.Event{{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: "c1", Name: "read_file", Arguments: `{"path":"x"}`}}}},
		RecordedStep{Events: []llm.Event{{Type: llm.EventText, Text: "done"}, {Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 3, CompletionTokens: 1, Requests: 1}}}},
	)
	rt := agent.New(agent.Config{
		AgentID: "harness", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000},
		Client: client, System: "system", Cwd: t.TempDir(), Mode: domain.ModeBuild, Tools: tools.NewRegistry(), MaxSteps: 3,
	})
	res, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "go"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(client.Requests()) != 2 || len(client.Models()) != 2 || len(res.Records) != 2 {
		t.Fatalf("requests=%d records=%d", len(client.Requests()), len(res.Records))
	}
	clock.Advance(5 * time.Second)
	if !clock.Now().Equal(time.Date(2026, 4, 5, 6, 7, 13, 0, time.UTC)) {
		t.Fatalf("clock = %s", clock.Now())
	}
}

func TestSyntheticRecordedScenarioUsesRealGitSQLiteAndTools(t *testing.T) {
	dir := t.TempDir()
	for _, args := range [][]string{{"init", "-q"}, {"config", "user.email", "harness@example.com"}, {"config", "user.name", "harness"}, {"config", "core.autocrlf", "false"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-qm", "init"}} {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "harness.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tr, err := tracker.New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Create(context.Background(), tracker.CreateInput{Title: "recorded task", Complexity: 2, Status: tracker.StatusReady, CreatedBy: "user"}, "user"); err != nil {
		t.Fatal(err)
	}
	client := NewScriptedClient(nil,
		RecordedStep{Events: []llm.Event{{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: "bad", Name: "edit_file", Arguments: `{"path":"README.md","old_string":"missing text","new_string":"x"}`}}}},
		RecordedStep{Events: []llm.Event{{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: "ok", Name: "write_file", Arguments: `{"path":"result.txt","content":"synthetic result"}`}}}},
		RecordedStep{Events: []llm.Event{{Type: llm.EventText, Text: "completed"}, {Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 10, CompletionTokens: 3, Requests: 1}}, {Type: llm.EventDone}}},
	)
	rt := agent.New(agent.Config{
		AgentID: "harness", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000},
		Client: client, System: "system", Cwd: dir, Mode: domain.ModeBuild, Tools: tools.Builtins(), MaxSteps: 5,
	})
	res, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "perform the recorded task"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Records) != 3 || len(res.Spans) < 2 {
		t.Fatalf("records=%d spans=%d", len(res.Records), len(res.Spans))
	}
	foundDiagnostic := false
	for _, m := range res.Messages {
		if m.Role == domain.RoleTool && m.ToolCallID == "bad" && strings.Contains(m.Content, "version ") && strings.Contains(m.Content, "read_file") {
			foundDiagnostic = true
		}
	}
	if !foundDiagnostic {
		t.Fatalf("edit diagnostic missing: %#v", res.Messages)
	}
	if data, err := os.ReadFile(filepath.Join(dir, "result.txt")); err != nil || string(data) != "synthetic result" {
		t.Fatalf("result file = %q %v", data, err)
	}
	obs := []Observation{{Scenario: "edit-error", Variant: "A", Run: 1, DurationMS: 1000, Requests: 4, Success: true, ChecksPassed: true}}
	if report := Analyze(obs); len(report.Stats) != 1 || report.Stats[0].Runs != 1 {
		t.Fatalf("report = %#v", report)
	}
}

func TestAnalyzeABRequiresSuccessChecksAndImprovements(t *testing.T) {
	clock := NewFakeClock(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	_ = clock
	observations := []Observation{
		{Scenario: "report", Variant: "A", Run: 1, DurationMS: 1000, Requests: 8, Success: true, ChecksPassed: true},
		{Scenario: "report", Variant: "A", Run: 2, DurationMS: 1200, Requests: 8, Success: true, ChecksPassed: true},
		{Scenario: "report", Variant: "A", Run: 3, DurationMS: 1400, Requests: 10, Success: false, ChecksPassed: true, FailureReason: "timeout"},
		{Scenario: "report", Variant: "B", Run: 1, DurationMS: 550, Requests: 6, Success: true, ChecksPassed: true, FirstTryAccepted: true},
		{Scenario: "report", Variant: "B", Run: 2, DurationMS: 600, Requests: 5, Success: true, ChecksPassed: true, FirstTryAccepted: true},
		{Scenario: "report", Variant: "B", Run: 3, DurationMS: 650, Requests: 6, Success: true, ChecksPassed: true, FirstTryAccepted: true},
		{Scenario: "risky", Variant: "A", Run: 1, DurationMS: 1000, Requests: 8, Success: true, ChecksPassed: true},
		{Scenario: "risky", Variant: "B", Run: 1, DurationMS: 500, Requests: 5, Success: true, ChecksPassed: false},
	}
	report := Analyze(observations)
	if len(report.Comparisons) != 2 {
		t.Fatalf("comparisons = %#v", report.Comparisons)
	}
	var reportCmp, riskyCmp Comparison
	for _, c := range report.Comparisons {
		if c.Scenario == "report" {
			reportCmp = c
		} else {
			riskyCmp = c
		}
	}
	if !reportCmp.Accepted || reportCmp.DurationReduction < 50 || reportCmp.RequestReduction < 25 {
		t.Fatalf("report comparison = %#v", reportCmp)
	}
	if riskyCmp.Accepted || !strings.Contains(riskyCmp.Note, "mandatory checks") {
		t.Fatalf("risky comparison = %#v", riskyCmp)
	}
	// p95 remains absent until 30 runs.
	for _, s := range report.Stats {
		if s.P95DurationMS != nil {
			t.Fatalf("p95 appeared with fewer than 30 runs: %#v", s)
		}
	}
	many := make([]Observation, 0, 30)
	for i := 0; i < 30; i++ {
		many = append(many, Observation{Scenario: "many", Variant: "A", Run: i + 1, DurationMS: int64(100 + i), Requests: 1, Success: true, ChecksPassed: true})
	}
	withP95 := Analyze(many)
	if withP95.Stats[0].P95DurationMS == nil || *withP95.Stats[0].P95DurationMS != 128 {
		t.Fatalf("p95 = %#v", withP95.Stats[0].P95DurationMS)
	}
	schedule := Schedule([]string{"one"}, 2)
	if len(schedule) != 4 || schedule[0].Variant != "A" || schedule[1].Variant != "B" || schedule[2].Variant != "B" || schedule[3].Variant != "A" {
		t.Fatalf("schedule = %#v", schedule)
	}
	raw, _ := json.Marshal(report)
	loaded, err := LoadObservations(raw)
	if err == nil || loaded != nil {
		// report JSON is not an observation list; loader rejects without panic
		t.Fatalf("unexpected loader result: %#v %v", loaded, err)
	}
	md := Markdown(report)
	if !strings.Contains(md, "Median active") || !strings.Contains(md, "rejected:") || !strings.Contains(md, "timeout") {
		t.Fatalf("markdown = %s", md)
	}
}

var _ = config.Permissions{}

package prompt

import (
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

func TestWorkerSystemRolePrompts(t *testing.T) {
	cfg := &config.Config{}
	verifier := config.WorkerConfig{ID: "verifier", Tools: []string{"read_file", "shell"}}
	text := WorkerSystem(cfg, domain.Task{ID: "T-1", Title: "QA", Spec: "verify", Kind: "research"}, verifier, "C:/repo")
	if !strings.Contains(text, "Conclave VERIFIER") || !strings.Contains(text, "PASS or FAIL") {
		t.Fatalf("verifier prompt missing role text: %s", text)
	}
	researcher := config.WorkerConfig{ID: "researcher", Tools: []string{"read_file"}}
	text = WorkerSystem(cfg, domain.Task{ID: "T-2", Title: "Research", Spec: "design", Kind: "work"}, researcher, "C:/repo")
	if !strings.Contains(text, "Conclave RESEARCHER") || !strings.Contains(text, "read-only") {
		t.Fatalf("researcher prompt missing role text: %s", text)
	}
}

func TestRolePromptsPreventLoopsAndReadOnlyWrites(t *testing.T) {
	cfg := &config.Config{}
	verifier := config.WorkerConfig{ID: "verifier", Tools: []string{"read_file", "shell"}}
	text := WorkerSystem(cfg, domain.Task{ID: "T-1", Title: "QA", Spec: "verify"}, verifier, "C:/repo")
	if !strings.Contains(text, "strictly read-only") || !strings.Contains(text, "do NOT fix it") {
		t.Fatalf("verifier prompt missing strict read-only guard: %s", text)
	}
	review := ReviewSystem(cfg, &domain.Run{Goal: "goal"})
	if !strings.Contains(review, "NOT failures") || !strings.Contains(review, "optional follow-up") {
		t.Fatalf("review prompt missing suggestion semantics: %s", review)
	}
	if !strings.Contains(review, "deterministic verification") {
		t.Fatalf("review prompt missing deterministic evidence guidance: %s", review)
	}
}

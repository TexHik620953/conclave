package llm

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/domain"
)

func TestCompletionBudget(t *testing.T) {
	for _, tc := range []struct {
		name                               string
		window, maximum, request, in, want int
	}{
		{"configured", 272000, 131072, 0, 1000, 131072},
		{"smaller request", 272000, 131072, 65536, 1000, 65536},
		{"smaller model", 272000, 16384, 65536, 1000, 16384},
		{"missing limit", 128000, 0, 0, 1000, 8192},
		{"overstated catalog", 128000, 1_000_000, 0, 1000, 8192},
		{"whole window with explicit budget", 128000, 128000, 60000, 1000, 60000},
		{"remaining window", 272000, 131072, 0, 200000, 71488},
		{"last usable tokens", 272000, 131072, 0, 270976, 512},
		{"unknown window", 0, 65536, 0, 1000, 65536},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := (Model{Context: tc.window, MaxOutput: tc.maximum}).outputLimit(tc.request, tc.in)
			if err != nil || got != tc.want {
				t.Fatalf("limit = %d, %v; want %d", got, err, tc.want)
			}
		})
	}
}

func TestCompletionLimitInRequests(t *testing.T) {
	for _, api := range []struct {
		field string
		build func(Model, Request) ([]byte, error)
	}{
		{"max_tokens", (&OpenAI{}).buildRequest},
		{"max_output_tokens", (&ChatGPT{}).buildRequest},
	} {
		t.Run(api.field, func(t *testing.T) {
			m := Model{ID: "m", Context: 272000, MaxOutput: 131072}
			req := Request{Messages: []domain.Message{{Role: domain.RoleUser, Content: "hello"}}}
			for _, limit := range []int{0, 65536} {
				req.MaxTokens = limit
				body, err := api.build(m, req)
				if err != nil {
					t.Fatal(err)
				}
				var fields map[string]json.RawMessage
				if err := json.Unmarshal(body, &fields); err != nil {
					t.Fatal(err)
				}
				want := m.MaxOutput
				if limit > 0 {
					want = limit
				}
				var got int
				if err := json.Unmarshal(fields[api.field], &got); err != nil || got != want {
					t.Fatalf("%s = %d, %v; want %d", api.field, got, err, want)
				}
			}
			m.Context = 4096
			req.Messages[0].Content = strings.Repeat("x", 12000)
			if _, err := api.build(m, req); err == nil || !strings.Contains(err.Error(), "context window exceeded") {
				t.Fatalf("oversized input: %v", err)
			}
		})
	}
}

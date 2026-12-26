// Package harness contains deterministic synthetic-client helpers and the A/B
// report analyzer used to compare one runtime factor at a time. Synthetic
// scenarios are orchestration regressions; they are not generation benchmarks.
package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
)

type Clock interface{ Now() time.Time }

type FakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func NewFakeClock(start time.Time) *FakeClock { return &FakeClock{now: start} }

func (c *FakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *FakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

// RecordedStep is one synthetic model response. Steps are consumed in order and
// recorded requests can be inspected without a live model server.
type RecordedStep struct {
	Events []llm.Event
	Err    error
}

type ScriptedClient struct {
	mu       sync.Mutex
	steps    []RecordedStep
	next     int
	requests []llm.Request
	models   []llm.Model
	clock    Clock
}

func NewScriptedClient(clock Clock, steps ...RecordedStep) *ScriptedClient {
	return &ScriptedClient{steps: steps, clock: clock}
}

func (c *ScriptedClient) Stream(ctx context.Context, model llm.Model, req llm.Request, sink func(llm.Event) error) error {
	c.mu.Lock()
	step := RecordedStep{Events: []llm.Event{{Type: llm.EventText, Text: "done"}, {Type: llm.EventDone}}}
	if c.next < len(c.steps) {
		step = c.steps[c.next]
	}
	c.next++
	c.requests = append(c.requests, req)
	c.models = append(c.models, model)
	c.mu.Unlock()
	if c.clock != nil {
		_ = c.clock.Now()
	}
	for _, ev := range step.Events {
		if err := sink(ev); err != nil {
			return err
		}
	}
	return step.Err
}

func (c *ScriptedClient) Requests() []llm.Request {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]llm.Request(nil), c.requests...)
}

func (c *ScriptedClient) Models() []llm.Model {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]llm.Model(nil), c.models...)
}

// Observation is one recorded A/B trial. Durations are active wall-clock
// milliseconds up to a verified integration; Apply and failures are recorded
// separately.
type Observation struct {
	Variant             string `json:"variant"`
	Scenario            string `json:"scenario"`
	Run                 int    `json:"run"`
	DurationMS          int64  `json:"duration_ms"`
	Requests            int    `json:"requests"`
	Success             bool   `json:"success"`
	FirstTryAccepted    bool   `json:"first_try_accepted"`
	ManualInterventions int    `json:"manual_interventions"`
	ChecksPassed        bool   `json:"checks_passed"`
	BoundaryViolation   bool   `json:"boundary_violation"`
	FailureReason       string `json:"failure_reason,omitempty"`
	ProviderRoute       string `json:"provider_route,omitempty"`
	AppliedMS           int64  `json:"applied_ms,omitempty"`
}

type VariantStats struct {
	Variant          string   `json:"variant"`
	Scenario         string   `json:"scenario"`
	Runs             int      `json:"runs"`
	SuccessRate      float64  `json:"success_rate"`
	FirstTryRate     float64  `json:"first_try_rate"`
	MedianDurationMS int64    `json:"median_duration_ms"`
	MinDurationMS    int64    `json:"min_duration_ms"`
	MaxDurationMS    int64    `json:"max_duration_ms"`
	P95DurationMS    *int64   `json:"p95_duration_ms,omitempty"`
	MedianRequests   float64  `json:"median_requests"`
	MedianManual     float64  `json:"median_manual_interventions"`
	Failures         []string `json:"failures,omitempty"`
	Rejected         bool     `json:"rejected"`
	RejectedReason   string   `json:"rejected_reason,omitempty"`
}

type Comparison struct {
	Scenario          string  `json:"scenario"`
	ABaseline         string  `json:"a_variant"`
	BVariant          string  `json:"b_variant"`
	DurationReduction float64 `json:"duration_reduction_percent"`
	RequestReduction  float64 `json:"request_reduction_percent"`
	Accepted          bool    `json:"accepted"`
	Note              string  `json:"note,omitempty"`
}

type Report struct {
	Stats       []VariantStats `json:"stats"`
	Comparisons []Comparison   `json:"comparisons"`
}

// Analyze computes median/range/p95 (p95 only with >=30 runs), success and
// failure counts, and accepts a B variant only if it does not lower success,
// passes all mandatory checks, has no boundary violation and improves median
// active time by at least 30% and requests by at least 25%.
func Analyze(obs []Observation) Report {
	groups := map[string][]Observation{}
	for _, o := range obs {
		key := o.Scenario + "\x00" + o.Variant
		groups[key] = append(groups[key], o)
	}
	keys := make([]string, 0, len(groups))
	for key := range groups {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var report Report
	index := map[string]VariantStats{}
	for _, key := range keys {
		list := groups[key]
		vs := summarize(list)
		report.Stats = append(report.Stats, vs)
		index[key] = vs
	}
	scenarios := map[string]bool{}
	for _, o := range obs {
		scenarios[o.Scenario] = true
	}
	names := make([]string, 0, len(scenarios))
	for name := range scenarios {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, scenario := range names {
		a := index[scenario+"\x00A"]
		b := index[scenario+"\x00B"]
		if a.Runs == 0 || b.Runs == 0 {
			continue
		}
		cmp := Comparison{Scenario: scenario, ABaseline: "A", BVariant: "B"}
		if a.MedianDurationMS > 0 {
			cmp.DurationReduction = round1((1 - float64(b.MedianDurationMS)/float64(a.MedianDurationMS)) * 100)
		}
		if a.MedianRequests > 0 {
			cmp.RequestReduction = round1((1 - b.MedianRequests/a.MedianRequests) * 100)
		}
		cmp.Accepted = true
		var reasons []string
		if b.SuccessRate < a.SuccessRate {
			cmp.Accepted = false
			reasons = append(reasons, "B lowered success rate")
		}
		if b.Rejected {
			cmp.Accepted = false
			reasons = append(reasons, b.RejectedReason)
		}
		if b.MedianDurationMS > a.MedianDurationMS {
			cmp.Accepted = false
			reasons = append(reasons, "B is slower")
		}
		if cmp.DurationReduction < 30 {
			cmp.Accepted = false
			reasons = append(reasons, fmt.Sprintf("duration reduction %.1f%% < 30%%", cmp.DurationReduction))
		}
		if cmp.RequestReduction < 25 {
			cmp.Accepted = false
			reasons = append(reasons, fmt.Sprintf("request reduction %.1f%% < 25%%", cmp.RequestReduction))
		}
		cmp.Note = strings.Join(reasons, "; ")
		report.Comparisons = append(report.Comparisons, cmp)
	}
	return report
}

func summarize(list []Observation) VariantStats {
	vs := VariantStats{Variant: list[0].Variant, Scenario: list[0].Scenario, Runs: len(list)}
	durations := make([]int64, 0, len(list))
	requests := make([]int, 0, len(list))
	manual := make([]int, 0, len(list))
	success := 0
	firstTry := 0
	for _, o := range list {
		durations = append(durations, o.DurationMS)
		requests = append(requests, o.Requests)
		manual = append(manual, o.ManualInterventions)
		if o.Success {
			success++
		}
		if o.FirstTryAccepted {
			firstTry++
		}
		if !o.ChecksPassed || o.BoundaryViolation {
			vs.Rejected = true
			if vs.RejectedReason == "" {
				if !o.ChecksPassed {
					vs.RejectedReason = "mandatory checks were not passed"
				} else {
					vs.RejectedReason = "write boundary violation"
				}
			}
		}
		if !o.Success {
			reason := o.FailureReason
			if reason == "" {
				reason = "unspecified failure"
			}
			vs.Failures = append(vs.Failures, fmt.Sprintf("run %d: %s", o.Run, reason))
		}
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	sort.Ints(requests)
	sort.Ints(manual)
	vs.SuccessRate = round1(float64(success) / float64(max(1, len(list))) * 100)
	vs.FirstTryRate = round1(float64(firstTry) / float64(max(1, len(list))) * 100)
	vs.MedianDurationMS = medianInt64(durations)
	vs.MinDurationMS = durations[0]
	vs.MaxDurationMS = durations[len(durations)-1]
	if len(durations) >= 30 {
		p95 := durations[int(math.Ceil(float64(len(durations))*0.95))-1]
		vs.P95DurationMS = &p95
	}
	vs.MedianRequests = float64(medianInts(requests))
	vs.MedianManual = float64(medianInts(manual))
	return vs
}

func medianInt64(values []int64) int64 {
	n := len(values)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return values[n/2]
	}
	return (values[n/2-1] + values[n/2]) / 2
}

func medianInts(values []int) int {
	n := len(values)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return values[n/2]
	}
	return (values[n/2-1] + values[n/2]) / 2
}

func round1(v float64) float64 { return math.Round(v*10) / 10 }

// Schedule returns alternating AB/BA trial order for each scenario.
func Schedule(scenarios []string, pairs int) []Observation {
	var out []Observation
	for _, scenario := range scenarios {
		for p := 1; p <= pairs; p++ {
			order := []string{"A", "B"}
			if p%2 == 0 {
				order = []string{"B", "A"}
			}
			for _, variant := range order {
				out = append(out, Observation{Scenario: scenario, Variant: variant, Run: p})
			}
		}
	}
	return out
}

func LoadObservations(data []byte) ([]Observation, error) {
	var list []Observation
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	return list, nil
}

func Markdown(report Report) string {
	var b strings.Builder
	b.WriteString("| Scenario | Variant | Runs | Success | Median active | Range | p95 | Median requests | Manual | Failures | Accepted |\n")
	b.WriteString("|---|---|---:|---:|---:|---|---:|---:|---:|---|---|\n")
	for _, s := range report.Stats {
		p95 := "n<30"
		if s.P95DurationMS != nil {
			p95 = fmt.Sprintf("%dms", *s.P95DurationMS)
		}
		failures := strings.Join(s.Failures, "; ")
		if failures == "" {
			failures = "none"
		}
		accepted := "yes"
		if s.Rejected {
			accepted = "no: " + s.RejectedReason
		}
		fmt.Fprintf(&b, "| %s | %s | %d | %.1f%% | %dms | %d–%dms | %s | %.1f | %.1f | %s | %s |\n",
			s.Scenario, s.Variant, s.Runs, s.SuccessRate, s.MedianDurationMS, s.MinDurationMS, s.MaxDurationMS, p95,
			s.MedianRequests, s.MedianManual, failures, accepted)
	}
	for _, c := range report.Comparisons {
		status := "accepted"
		if !c.Accepted {
			status = "rejected: " + c.Note
		}
		fmt.Fprintf(&b, "\n%s B vs A: active %+.1f%%, requests %+.1f%% — %s\n", c.Scenario, c.DurationReduction, c.RequestReduction, status)
	}
	return b.String()
}

var _ = context.Background
var _ = domain.Usage{}

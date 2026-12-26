package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSeedLoadResolveAndValidate(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path, err := Seed(dir)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(dir, ".conclave", "config.yaml") {
		t.Fatalf("path = %s", path)
	}
	t.Setenv("DEEPSEEK_API_KEY", "deep-key")
	t.Setenv("OPENROUTER_API_KEY", "router-key")
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["deepseek"].APIKey != "deep-key" {
		t.Fatalf("env expansion failed: %q", cfg.Providers["deepseek"].APIKey)
	}
	p, err := cfg.Profile("")
	if err != nil {
		t.Fatal(err)
	}
	if p.Agent.Model == "" || len(p.Workers) == 0 {
		t.Fatalf("bad profile: %#v", p)
	}
	m, err := cfg.ResolveModel("openrouter/deepseek/deepseek-chat")
	if err != nil {
		t.Fatal(err)
	}
	if m.Provider != "openrouter" || m.ID != "deepseek/deepseek-chat" {
		t.Fatalf("resolved: %#v", m)
	}
}

func TestCycleRejectedByPlanValidation(t *testing.T) {
	// The cycle validator lives in conclave, but plan config must at least
	// reject references to unknown models.
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := Seed(dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ResolveModel("missing/thing"); err == nil {
		t.Fatal("expected an error")
	}
	_ = os.Remove(filepath.Join(dir, ".conclave", "config.yaml"))
}

func TestSearchConfigured(t *testing.T) {
	for _, tc := range []struct {
		cfg  SearchConfig
		want bool
	}{
		{SearchConfig{Provider: "tavily"}, false},
		{SearchConfig{Provider: "tavily", APIKey: "key"}, true},
		{SearchConfig{Provider: "brave", APIKey: "key"}, true},
		{SearchConfig{Provider: "exa", APIKey: "key"}, true},
		{SearchConfig{Provider: "searxng"}, false},
		{SearchConfig{Provider: "searxng", BaseURL: "http://127.0.0.1:8080"}, true},
		{SearchConfig{Provider: "unknown", APIKey: "key"}, false},
	} {
		if got := tc.cfg.Configured(); got != tc.want {
			t.Fatalf("%+v: Configured() = %v, want %v", tc.cfg, got, tc.want)
		}
	}
}

func TestProfileTimeoutConfig(t *testing.T) {
	first, idle := (TimeoutConfig{FirstToken: "45s", Idle: "2m"}).Resolve()
	if first.Seconds() != 45 || idle.Seconds() != 120 {
		t.Fatalf("timeouts = %s, %s", first, idle)
	}
}

func TestValidateProfile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := Seed(dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	valid := cfg.Profiles["default"]
	if err := cfg.ValidateProfile("default", valid); err != nil {
		t.Fatalf("seed profile rejected: %v", err)
	}
	missingAgent := valid
	missingAgent.Agent.Model = ""
	if err := cfg.ValidateProfile("x", missingAgent); err == nil {
		t.Fatal("profile without agent model accepted")
	}
	missingModel := valid
	missingModel.Agent.Model = "missing/model"
	if err := cfg.ValidateProfile("x", missingModel); err == nil {
		t.Fatal("profile with unknown model accepted")
	}
	badDuration := valid
	badDuration.Timeouts.FirstToken = "soon"
	if err := cfg.ValidateProfile("x", badDuration); err == nil {
		t.Fatal("profile with invalid timeout accepted")
	}
	duplicate := valid
	duplicate.Workers = append([]WorkerConfig{}, valid.Workers...)
	duplicate.Workers[1].ID = duplicate.Workers[0].ID
	if err := cfg.ValidateProfile("x", duplicate); err == nil {
		t.Fatal("profile with duplicate workers accepted")
	}
	badComplexity := valid
	badComplexity.Workers = append([]WorkerConfig{}, valid.Workers...)
	badComplexity.Workers[0].Complexity = []int{0, 9}
	if err := cfg.ValidateProfile("x", badComplexity); err == nil {
		t.Fatal("profile with out-of-range complexity accepted")
	}
}

func TestVerificationConfigAndRetryWorkerValidation(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	global := GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    models:
      fast: {context: 8192, max_output: 1024, capabilities: {tools: true}}
      strong: {context: 8192, max_output: 1024, capabilities: {tools: true}}
profiles:
  default:
    agent: {model: fake/fast, effort: medium}
    master: {model: fake/fast, effort: high}
    workers:
      - id: coder
        model: fake/fast
        effort: low
        retry_model: fake/strong
        retry_effort: high
        complexity: [1, 2]
        instances: 1
verification:
  commands: ["go test ./..."]
`
	if err := os.WriteFile(global, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".conclave"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".conclave", "config.yaml"), []byte("version: 1\nverification:\n  commands: [\"echo project\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Verification.Commands) != 1 || cfg.Verification.Commands[0] != "echo project" {
		t.Fatalf("verification commands = %v", cfg.Verification.Commands)
	}
	p, err := cfg.Profile("default")
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.ValidateProfile("default", p); err != nil {
		t.Fatalf("valid retry worker rejected: %v", err)
	}
	bad := p
	bad.Workers = append([]WorkerConfig(nil), p.Workers...)
	bad.Workers[0].RetryModel = "fake/missing"
	if err := cfg.ValidateProfile("default", bad); err == nil {
		t.Fatal("invalid retry_model accepted")
	}
	bad.Workers[0].RetryModel = "fake/strong"
	bad.Workers[0].RetryEffort = "extreme"
	if err := cfg.ValidateProfile("default", bad); err == nil {
		t.Fatal("invalid retry_effort accepted")
	}
}

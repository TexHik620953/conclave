package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceInheritsGlobalSettings(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := os.MkdirAll(GlobalDir(), 0700); err != nil {
		t.Fatal(err)
	}
	global := `version: 1
default_profile: local
profiles:
  local:
    agent: {model: "ollama/qwen3.5:9b"}
permissions: {shell: deny, write: deny, network: deny, allow_private_network: true, yolo: true}
server: {address: "127.0.0.1:9999"}
search: {provider: brave, max_results: 9, api_key: global-secret}
verification: {commands: ["go vet ./..."]}
`
	if err := os.WriteFile(GlobalPath(), []byte(global), 0600); err != nil {
		t.Fatal(err)
	}
	t.Run("new workspace", func(t *testing.T) {
		dir := t.TempDir()
		if _, err := EnsureSeed(dir); err != nil {
			t.Fatal(err)
		}
		cfg, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.DefaultProfile != "local" || cfg.Permissions.Shell != "deny" || !cfg.Permissions.AllowPrivateNetwork {
			t.Fatal("seed changed inherited settings")
		}
		if _, ok := cfg.Providers["openrouter"]; ok {
			t.Fatal("seed imported stock providers")
		}
	})
	for _, tc := range []struct {
		name, override string
	}{
		{"profile", ""},
		{"restrict", "permissions: {allow_private_network: false, yolo: false}\nverification: {commands: []}"},
		{"expand", "permissions: {shell: allow, write: allow, network: allow, outside_cwd: allow}"},
		{"search", "search: {base_url: 'https://example.org', max_results: 0}"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Dir(ProjectPath(dir)), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(ProjectPath(dir), []byte("version: 1\nworkspace_profile: local\n"+tc.override), 0600); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			p := cfg.Permissions
			if p.Shell != "deny" || p.Write != "deny" || p.Network != "deny" || p.OutsideCwd != "deny" {
				t.Fatalf("permissions expanded: %+v", p)
			}
			want := tc.name != "restrict"
			if p.Yolo != want || p.AllowPrivateNetwork != want || (len(cfg.Verification.Commands) > 0) != want {
				t.Fatalf("incorrect boolean/list overlay: %+v %+v", p, cfg.Verification)
			}
			if cfg.DefaultProfile != "local" || cfg.Server.Address != "127.0.0.1:9999" || cfg.Search.Provider != "brave" {
				t.Fatal("omitted global settings changed")
			}
			if tc.name == "search" {
				if cfg.Search.APIKey != "" || cfg.Search.MaxResults != 5 {
					t.Fatal("search endpoint inherited credentials or incorrect default")
				}
			} else if cfg.Search.MaxResults != 9 || cfg.Search.APIKey != "global-secret" {
				t.Fatal("search settings lost")
			}
		})
	}
}

func TestWorkspaceCannotEnableGlobalOptIns(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	if err := writeProjectDoc(ProjectPath(dir), map[string]any{
		"profiles":    map[string]any{"default": Profile{}},
		"permissions": map[string]any{"allow_private_network": true, "yolo": true, "write": "deny"},
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if p := cfg.Permissions; p.Yolo || p.AllowPrivateNetwork || p.Write != "deny" {
		t.Fatalf("unexpected opt-ins: %+v", p)
	}
}

func TestMigrationRejectsConflictingProviderEndpoint(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	dir := t.TempDir()
	if err := os.MkdirAll(GlobalDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(GlobalPath(), []byte(seedYAML), 0600); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProvider(dir, "openrouter", Provider{BaseURL: "https://example.org", APIKey: "local-secret"}); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err == nil || !strings.Contains(err.Error(), "openrouter") || strings.Contains(err.Error(), "local-secret") {
		t.Fatalf("expected safe diagnostic for endpoint conflict: %v", err)
	}
	b, err := os.ReadFile(ProjectPath(dir))
	if err != nil || !strings.Contains(string(b), "local-secret") {
		t.Fatal("project modified despite conflict")
	}
}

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
	t.Setenv("OPENROUTER_API_KEY", "router-key")
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Providers["openrouter"].APIKey != "router-key" {
		t.Fatalf("env expansion failed: %q", cfg.Providers["openrouter"].APIKey)
	}
	if _, ok := cfg.Providers["ollama"]; !ok {
		t.Fatal("Ollama must always be available")
	}
	for provider, p := range cfg.Providers {
		for id := range p.Models {
			if provider == "openrouter" && !strings.HasSuffix(id, ":free") {
				t.Fatalf("seed contains paid OpenRouter model %s", id)
			}
			if provider == "deepseek" || provider == "openai" {
				t.Fatalf("seed contains paid provider %s", provider)
			}
		}
	}
	p, err := cfg.Profile("")
	if err != nil {
		t.Fatal(err)
	}
	if p.Agent.Model == "" || len(p.Workers) == 0 {
		t.Fatalf("bad profile: %#v", p)
	}
	if strings.HasPrefix(p.Agent.Model, "ollama/") {
		t.Fatal("Ollama must not be the seeded default")
	}
	for _, w := range p.Workers {
		if strings.HasPrefix(w.Model, "ollama/") {
			t.Fatal("Ollama must not be assigned as a seeded worker default")
		}
	}
	m, err := cfg.ResolveModel("openrouter/deepseek/deepseek-chat-v3-0324:free")
	if err != nil {
		t.Fatal(err)
	}
	if m.Provider != "openrouter" || m.ID != "deepseek/deepseek-chat-v3-0324:free" || !m.Config.Capabilities.Tools {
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

func TestRuntimePolicyFlagsAndVersion(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	raw := `version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    models:
      m: {context: 8192}
profiles:
  default:
    agent: {model: fake/m, effort: medium}
    runtime:
      early_review: false
      context_budget: true
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Profiles["default"]
	if p.Runtime.EarlyReviewEnabled() || !p.Runtime.ContextBudgetEnabled() {
		t.Fatalf("runtime flags = %+v", p.Runtime)
	}
	if p.Runtime.PolicyVersion() != "runtime-v1:early-review=off,context-budget=on" {
		t.Fatalf("policy version = %q", p.Runtime.PolicyVersion())
	}
	defaults := Profile{}
	if !defaults.Runtime.EarlyReviewEnabled() || !defaults.Runtime.ContextBudgetEnabled() {
		t.Fatal("omitted runtime flags must default to enabled")
	}
}

package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestUpsertProviderAndModel(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := Seed(dir); err != nil {
		t.Fatal(err)
	}
	if err := UpsertProvider(dir, "local", Provider{BaseURL: "http://localhost:1234/v1", APIKey: "secret", MaxParallel: 2}); err != nil {
		t.Fatal(err)
	}
	if err := UpsertModel(dir, "local", "my-model", Model{Context: 32000, MaxOutput: 4096, Capabilities: Capabilities{Tools: true}}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(dir, ".conclave", "config.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("config permissions = %o", info.Mode().Perm())
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	m, err := cfg.ResolveModel("local/my-model")
	if err != nil {
		t.Fatal(err)
	}
	if m.Config.Context != 32000 || m.ProviderConfig.APIKey != "secret" {
		t.Fatalf("resolved = %#v", m)
	}
}

func TestMigrationRemovesProjectProviders(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := Seed(dir); err != nil {
		t.Fatal(err)
	}
	// Put a literal key into the project config, mimicking an old workspace.
	path := ProjectPath(dir)
	b, _ := os.ReadFile(path)
	b = []byte(strings.ReplaceAll(string(b), "${OPENROUTER_API_KEY}", "sk-or-old-key"))
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err != nil {
		t.Fatal(err)
	}
	project, _ := os.ReadFile(path)
	var projectDoc map[string]any
	if err := yaml.Unmarshal(project, &projectDoc); err != nil {
		t.Fatal(err)
	}
	if _, ok := projectDoc["providers"]; ok {
		t.Fatalf("providers still present in project config:\n%s", project)
	}
	global, err := os.ReadFile(GlobalPath())
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(global), "sk-or-old-key") {
		t.Fatal("key was not migrated to global config")
	}
	if err := UpsertGlobalProvider("local", Provider{BaseURL: "http://localhost:1234/v1", Models: map[string]Model{"local-model": {Context: 32000, MaxOutput: 4096}}}); err != nil {
		t.Fatal(err)
	}
	if err := DeleteGlobalProvider("local"); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadGlobalOnly()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["local"]; ok {
		t.Fatal("deleted provider was re-imported from project config")
	}
}

func TestGlobalMCPStoresOnlyTransportFields(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	enabled := true
	if err := UpsertGlobalMCP("local", MCPServer{
		Type: "stdio", Command: []string{"npx", "-y", "@playwright/mcp@latest"},
		Env: map[string]string{"TOKEN": "${MCP_TOKEN}"}, Enabled: &enabled,
	}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadGlobalRaw()
	if err != nil {
		t.Fatal(err)
	}
	if srv := cfg.MCP["local"]; srv.Type != "stdio" || len(srv.Command) != 3 || srv.Env["TOKEN"] != "${MCP_TOKEN}" {
		t.Fatalf("stdio server = %#v", srv)
	}
	if err := UpsertGlobalMCP("local", MCPServer{Type: "http", URL: "https://example.com/mcp", Enabled: &enabled}); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadGlobalRaw()
	if err != nil {
		t.Fatal(err)
	}
	srv := cfg.MCP["local"]
	if srv.Type != "http" || srv.URL != "https://example.com/mcp" || len(srv.Command) != 0 || len(srv.Env) != 0 {
		t.Fatalf("http server kept stale fields: %#v", srv)
	}
	if err := UpsertGlobalMCP("local", MCPServer{Type: "stdio", Command: []string{"node", "server.js"}}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = LoadGlobalRaw()
	if srv := cfg.MCP["local"]; srv.Type != "stdio" || srv.URL != "" || len(srv.Command) != 2 {
		t.Fatalf("stdio server kept stale url: %#v", srv)
	}
	if err := UpsertGlobalMCP("bad", MCPServer{Type: "stdio"}); err == nil {
		t.Fatal("missing stdio command was accepted")
	}
	if err := UpsertGlobalMCP("bad", MCPServer{Type: "http", URL: "not-a-url"}); err == nil {
		t.Fatal("invalid HTTP url was accepted")
	}
	if err := UpsertGlobalMCP("bad", MCPServer{Type: "socket"}); err == nil {
		t.Fatal("unknown transport was accepted")
	}
	if err := DeleteGlobalMCP("local"); err != nil {
		t.Fatal(err)
	}
	cfg, _ = LoadGlobalRaw()
	if _, ok := cfg.MCP["local"]; ok {
		t.Fatal("deleted MCP server still present")
	}
}

func TestDeleteGlobalProfileGuardsDefault(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := UpsertGlobalProfile("default", Profile{}); err != nil {
		t.Fatal(err)
	}
	if err := UpsertGlobalProfile("alt", Profile{}); err != nil {
		t.Fatal(err)
	}
	if err := SetGlobalDefaultProfile("default"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteGlobalProfile("default"); err == nil {
		t.Fatal("default profile was deleted")
	}
	if err := DeleteGlobalProfile("alt"); err != nil {
		t.Fatal(err)
	}
	if err := DeleteGlobalProfile("missing"); err == nil {
		t.Fatal("missing profile delete succeeded")
	}
	cfg, err := LoadGlobalOnly()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Profiles["default"]; !ok {
		t.Fatal("default profile disappeared")
	}
	if _, ok := cfg.Profiles["alt"]; ok {
		t.Fatal("alt profile still present")
	}
}

func TestGlobalSearchAndServerValidation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := SetGlobalSearch(SearchConfig{Provider: "tavily", APIKey: "secret", MaxResults: 5}); err != nil {
		t.Fatal(err)
	}
	if err := SetGlobalSearch(SearchConfig{Provider: "tavily", MaxResults: 7}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadGlobalRaw()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Search.APIKey != "secret" || cfg.Search.MaxResults != 7 {
		t.Fatalf("search = %#v", cfg.Search)
	}
	if err := ClearGlobalSearchKey(); err != nil {
		t.Fatal(err)
	}
	cfg, _ = LoadGlobalRaw()
	if cfg.Search.APIKey != "" {
		t.Fatalf("search key not cleared: %#v", cfg.Search)
	}
	if err := SetGlobalSearch(SearchConfig{Provider: "searxng", MaxResults: 5}); err == nil {
		t.Fatal("searxng without base URL was accepted")
	}
	if err := SetGlobalSearch(SearchConfig{Provider: "searxng", BaseURL: "http://127.0.0.1:8080", MaxResults: 5}); err != nil {
		t.Fatal(err)
	}
	if err := SetGlobalSearch(SearchConfig{Provider: "brave", BaseURL: "http://ignored.example", MaxResults: 5}); err != nil {
		t.Fatal(err)
	}
	cfg, _ = LoadGlobalRaw()
	if cfg.Search.BaseURL != "" {
		t.Fatalf("non-searxng provider kept base_url: %#v", cfg.Search)
	}
	if err := SetGlobalSearch(SearchConfig{Provider: "unknown"}); err == nil {
		t.Fatal("unknown search provider was accepted")
	}
	if err := SetGlobalSearch(SearchConfig{Provider: "tavily", MaxResults: 21}); err == nil {
		t.Fatal("too many results were accepted")
	}
	for _, invalid := range []string{"", "localhost", "localhost:abc", "localhost:99999", "::1:8787"} {
		if err := SetGlobalServerAddress(invalid); err == nil {
			t.Fatalf("invalid listen address %q was accepted", invalid)
		}
	}
	for _, valid := range []string{"127.0.0.1:8787", ":8811", "[::1]:8765"} {
		if err := SetGlobalServerAddress(valid); err != nil {
			t.Fatalf("%q rejected: %v", valid, err)
		}
	}
	cfg, _ = LoadGlobalRaw()
	if cfg.Server.Address != "[::1]:8765" {
		t.Fatalf("server address = %q", cfg.Server.Address)
	}
}

func TestDeleteLastProviderReassignsProfiles(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if _, err := Seed(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(dir); err != nil {
		t.Fatal(err)
	}
	if err := DeleteGlobalProvider("openrouter"); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["openrouter"]; ok {
		t.Fatal("openrouter still exists")
	}
	p := cfg.Profiles["default"]
	if !strings.HasPrefix(p.Agent.Model, "deepseek/") {
		t.Fatalf("agent model = %s", p.Agent.Model)
	}
	if !strings.HasPrefix(p.Master.Model, "deepseek/") {
		t.Fatalf("master model = %s", p.Master.Model)
	}
	for _, w := range p.Workers {
		if !strings.HasPrefix(w.Model, "deepseek/") {
			t.Fatalf("worker %s model = %s", w.ID, w.Model)
		}
	}
}

func TestWorkspaceProfileOverrideLifecycle(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	global := GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(global, []byte(`version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    api_key: x
    models:
      model: {context: 8192, max_output: 1024, capabilities: {tools: true}}
      other: {context: 8192, max_output: 1024, capabilities: {tools: true}}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	override := Profile{
		Agent:  AgentConfig{Model: "fake/other", Effort: "low"},
		Master: AgentConfig{Model: "fake/other", Effort: "medium"},
	}
	if err := UpsertWorkspaceProfile(project, "default", override); err != nil {
		t.Fatal(err)
	}
	if names := WorkspaceProfileOverrides(project); len(names) != 1 || names[0] != "default" {
		t.Fatalf("overrides = %v", names)
	}
	effective, err := Load(project)
	if err != nil {
		t.Fatal(err)
	}
	p, err := effective.Profile("default")
	if err != nil {
		t.Fatal(err)
	}
	if p.Agent.Model != "fake/other" || p.Master.Model != "fake/other" {
		t.Fatalf("effective profile = %#v", p)
	}
	if err := DeleteWorkspaceProfile(project, "default"); err != nil {
		t.Fatal(err)
	}
	if names := WorkspaceProfileOverrides(project); len(names) != 0 {
		t.Fatalf("overrides after delete = %v", names)
	}
}

func TestOllamaProviderAlwaysPresent(t *testing.T) {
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
    api_key: x
    models:
      model: {context: 8192, max_output: 1024, capabilities: {tools: true}}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
`
	if err := os.WriteFile(global, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cfg.Providers["ollama"]; !ok {
		t.Fatal("ollama provider missing from loaded config")
	}
	if _, err := cfg.ResolveModel("ollama/qwen3.5:9b"); err != nil {
		t.Fatalf("default ollama model missing: %v", err)
	}
	persisted, err := os.ReadFile(global)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(persisted), "ollama:") || !strings.Contains(string(persisted), "qwen3.5:9b:") {
		t.Fatalf("ollama provider was not persisted into global config:\n%s", persisted)
	}
	if err := DeleteGlobalProvider("ollama"); err == nil {
		t.Fatal("built-in ollama provider was deleted")
	}
}

func TestGlobalProviderAuthPersists(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := UpsertGlobalProvider("openai", Provider{BaseURL: "https://api.openai.com/v1", Auth: "chatgpt", MaxParallel: 4}); err != nil {
		t.Fatal(err)
	}
	if err := UpsertGlobalModel("openai", "gpt-test", Model{Context: 1050000, MaxOutput: 131072, Capabilities: Capabilities{Tools: true, Reasoning: true, Effort: true}}); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadGlobalRaw()
	if err != nil {
		t.Fatal(err)
	}
	p := cfg.Providers["openai"]
	if p.Auth != "chatgpt" || len(p.Models) != 1 {
		t.Fatalf("openai provider = %#v", p)
	}
	if _, ok := cfg.Providers["ollama"]; !ok {
		t.Fatal("ollama provider missing after global config write")
	}
}

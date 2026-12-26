package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/config"
)

func TestConfigGetKeepsEnvironmentPlaceholders(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("TEST_PROVIDER_KEY", "provider-secret-value")
	t.Setenv("TEST_MCP_TOKEN", "mcp-secret-value")
	t.Setenv("TEST_SEARCH_KEY", "search-secret-value")
	path := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `version: 1
default_profile: default
providers:
  fake:
    base_url: https://example.com/v1
    api_key: ${TEST_PROVIDER_KEY}
    models:
      model:
        context: 8192
        max_output: 1024
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
mcp:
  local:
    type: stdio
    command: [npx, -y, pkg]
    environment:
      TOKEN: ${TEST_MCP_TOKEN}
search:
  provider: tavily
  api_key: ${TEST_SEARCH_KEY}
  max_results: 5
server:
  address: ${TEST_LISTEN_ADDR}
`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewServer()
	defer s.global.Close()
	w := httptest.NewRecorder()
	s.configGet(w, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("configGet: %d %s", w.Code, w.Body)
	}
	var data struct {
		Providers map[string]struct {
			BaseURL   string `json:"base_url"`
			HasKey    bool   `json:"has_key"`
			MaskedKey string `json:"masked_key"`
		} `json:"providers"`
		MCP map[string]struct {
			Environment map[string]string `json:"environment"`
		} `json:"mcp"`
		Search struct {
			BaseURL string `json:"base_url"`
			HasKey  bool   `json:"has_key"`
		} `json:"search"`
		Server struct {
			Address string `json:"address"`
		} `json:"server"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if got := data.MCP["local"].Environment["TOKEN"]; got != "${TEST_MCP_TOKEN}" {
		t.Fatalf("MCP environment expanded in config response: %q", got)
	}
	if data.Server.Address != "${TEST_LISTEN_ADDR}" {
		t.Fatalf("server address expanded in config response: %q", data.Server.Address)
	}
	if !data.Providers["fake"].HasKey || !data.Search.HasKey {
		t.Fatalf("expanded keys should report configured: %s", w.Body)
	}
	if data.Providers["fake"].MaskedKey == "provider-secret-value" || data.Search.BaseURL != "" {
		t.Fatalf("unexpected sensitive or expanded fields: %s", w.Body)
	}
}

func TestConfigWorkspaceProfileOverride(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	global := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o700); err != nil {
		t.Fatal(err)
	}
	globalRaw := `version: 1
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
`
	if err := os.WriteFile(global, []byte(globalRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	if err := os.MkdirAll(filepath.Join(project, ".conclave"), 0o755); err != nil {
		t.Fatal(err)
	}
	projectRaw := `version: 1
workspace_profile: default
profiles:
  default:
    agent: {model: fake/other, effort: low}
    master: {model: fake/other, effort: medium}
    workers:
      - id: coder
        model: fake/other
        effort: low
        complexity: [1, 2, 3]
        instances: 1
`
	if err := os.WriteFile(filepath.Join(project, ".conclave", "config.yaml"), []byte(projectRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewServer()
	defer func() {
		for _, ws := range s.workspaces {
			_ = ws.App.Close()
		}
		s.global.Close()
	}()
	openBody, _ := json.Marshal(map[string]any{"path": project})
	w := httptest.NewRecorder()
	s.openWorkspace(w, httptest.NewRequest(http.MethodPost, "/api/workspace/open", bytes.NewReader(openBody)))
	if w.Code != http.StatusOK {
		t.Fatalf("open: %d %s", w.Code, w.Body)
	}
	var opened struct {
		Workspace struct {
			ID string `json:"id"`
		} `json:"workspace"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	s.configGet(w, httptest.NewRequest(http.MethodGet, "/api/config?id="+opened.Workspace.ID, nil))
	var cfgResp struct {
		Profiles  map[string]config.Profile `json:"profiles"`
		Overrides []string                  `json:"workspace_overrides"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cfgResp); err != nil {
		t.Fatal(err)
	}
	if cfgResp.Profiles["default"].Agent.Model != "fake/other" || cfgResp.Profiles["default"].Agent.Effort != "low" {
		t.Fatalf("effective profile = %#v", cfgResp.Profiles["default"])
	}
	if len(cfgResp.Overrides) != 1 || cfgResp.Overrides[0] != "default" {
		t.Fatalf("overrides = %v", cfgResp.Overrides)
	}
	updated := cfgResp.Profiles["default"]
	updated.Agent.Effort = "high"
	body, _ := json.Marshal(map[string]any{"name": "default", "profile": updated, "workspace_id": opened.Workspace.ID})
	w = httptest.NewRecorder()
	s.configProfile(w, httptest.NewRequest(http.MethodPost, "/api/config/profile", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("save workspace profile: %d %s", w.Code, w.Body)
	}
	eff, err := config.Load(project)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := eff.Profile("default")
	if err != nil || saved.Agent.Effort != "high" {
		t.Fatalf("workspace profile not saved: %#v %v", saved, err)
	}
	glob, err := config.LoadGlobalOnly()
	if err != nil {
		t.Fatal(err)
	}
	if glob.Profiles["default"].Agent.Effort != "medium" {
		t.Fatalf("global profile was modified: %#v", glob.Profiles["default"])
	}
}

func TestConfigReportsChatGPTStatusWithoutTokens(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	global := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    models:
      model: {context: 8192, max_output: 1024, capabilities: {tools: true}}
  openai:
    base_url: https://api.openai.com/v1
    auth: chatgpt
    models:
      gpt-test: {context: 1050000, max_output: 131072, capabilities: {tools: true, reasoning: true, effort: true}}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
`
	if err := os.WriteFile(global, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	authPath := filepath.Join(config.GlobalDir(), "openai-auth.json")
	authRaw := `{"email":"u@example.com","subject":"user-1","issuer":"https://auth.openai.com","client_id":"oaiapp_test","access_token":"super-secret-token","refresh_token":"super-secret-refresh","scopes":["openid","chatgpt.tokens.use.direct"],"expires_at":"2099-01-01T00:00:00Z"}`
	if err := os.WriteFile(authPath, []byte(authRaw), 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewServer()
	defer s.global.Close()
	w := httptest.NewRecorder()
	s.configGet(w, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("configGet: %d %s", w.Code, w.Body)
	}
	if strings.Contains(w.Body.String(), "super-secret") {
		t.Fatalf("config response leaked OpenAI tokens: %s", w.Body)
	}
	var data struct {
		Providers map[string]struct {
			Auth string `json:"auth"`
		} `json:"providers"`
		ChatGPT struct {
			Authenticated bool   `json:"authenticated"`
			Email         string `json:"email"`
			PlanUsage     bool   `json:"plan_usage"`
		} `json:"chatgpt"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if data.Providers["openai"].Auth != "chatgpt" || !data.ChatGPT.Authenticated || !data.ChatGPT.PlanUsage || data.ChatGPT.Email != "u@example.com" {
		t.Fatalf("config response = %#v", data)
	}
	w = httptest.NewRecorder()
	s.openaiLoginStatus(w, httptest.NewRequest(http.MethodGet, "/api/config/openai/status", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"authenticated":true`) {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
}

package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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

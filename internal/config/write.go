package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

func validateBaseURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fmt.Errorf("URL is required")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("enter an http(s) URL")
	}
	return nil
}

func cleanStringMap(in map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range in {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		out[k] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func readProjectDoc(cwd string) (map[string]any, string, error) {
	path := ProjectPath(cwd)
	b, err := os.ReadFile(path)
	if err != nil {
		if !os.IsNotExist(err) {
			return nil, path, err
		}
		return map[string]any{}, path, nil
	}
	doc := map[string]any{}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, path, err
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, path, nil
}

func writeProjectDoc(path string, doc map[string]any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	b, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	// The project config may contain a literal key entered through the TUI.
	if err := os.WriteFile(path, b, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

func ensureMap(parent map[string]any, key string) map[string]any {
	if m, ok := parent[key].(map[string]any); ok {
		return m
	}
	m := map[string]any{}
	parent[key] = m
	return m
}

func modelsToMap(models map[string]Model) map[string]any {
	out := map[string]any{}
	for id, m := range models {
		out[id] = map[string]any{
			"context":    m.Context,
			"max_output": m.MaxOutput,
			"capabilities": map[string]any{
				"tools":     m.Capabilities.Tools,
				"reasoning": m.Capabilities.Reasoning,
				"effort":    m.Capabilities.Effort,
			},
		}
	}
	return out
}

// Global helpers -----------------------------------------------------------

func readGlobalDoc() (map[string]any, string, error) {
	path := GlobalPath()
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]any{}, path, nil
		}
		return nil, path, err
	}
	doc := map[string]any{}
	if err := yaml.Unmarshal(b, &doc); err != nil {
		return nil, path, err
	}
	if doc == nil {
		doc = map[string]any{}
	}
	return doc, path, nil
}

func providerEntry(p Provider) map[string]any {
	entry := map[string]any{"base_url": p.BaseURL}
	if p.APIKey != "" {
		entry["api_key"] = p.APIKey
	}
	if p.Auth != "" {
		entry["auth"] = p.Auth
	}
	if p.MaxParallel > 0 {
		entry["max_parallel"] = p.MaxParallel
	}
	if len(p.Headers) > 0 {
		entry["headers"] = p.Headers
	}
	if len(p.Models) > 0 {
		entry["models"] = modelsToMap(p.Models)
	}
	return entry
}

func ensureOllamaDoc(doc map[string]any) {
	providers := ensureMap(doc, "providers")
	if _, ok := providers["ollama"]; ok {
		return
	}
	providers["ollama"] = providerEntry(OllamaProvider())
}

// ensureGlobalOllama persists the built-in Ollama provider into an existing
// global config so it is always present across workspaces.
func ensureGlobalOllama() {
	if _, err := os.Stat(GlobalPath()); err != nil {
		return
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return
	}
	providers := ensureMap(doc, "providers")
	if _, ok := providers["ollama"]; ok {
		return
	}
	providers["ollama"] = providerEntry(OllamaProvider())
	_ = writeGlobalDoc(doc, path)
}

func writeGlobalDoc(doc map[string]any, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	ensureOllamaDoc(doc)
	b, err := yaml.Marshal(doc)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	if err := os.Chmod(tmp, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func UpsertGlobalProvider(name string, p Provider) error {
	name = strings.TrimSpace(strings.ToLower(name))
	if name == "" {
		return fmt.Errorf("provider name is required")
	}
	if strings.ContainsAny(name, "/ \t\r\n") {
		return fmt.Errorf("provider name cannot contain spaces or slashes")
	}
	if err := validateBaseURL(p.BaseURL); err != nil {
		return fmt.Errorf("provider base URL: %w", err)
	}
	p.BaseURL = strings.TrimSpace(p.BaseURL)
	if strings.EqualFold(strings.TrimSpace(p.Auth), "chatgpt") {
		if strings.TrimRight(p.BaseURL, "/") != "https://api.openai.com/v1" {
			return fmt.Errorf("ChatGPT sign-in requires the OpenAI API address")
		}
		p.Auth = "chatgpt"
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	providers := ensureMap(doc, "providers")
	entry := map[string]any{}
	if old, ok := providers[name].(map[string]any); ok {
		entry = old
		previous, _ := old["base_url"].(string)
		if strings.TrimRight(previous, "/") != strings.TrimRight(p.BaseURL, "/") {
			key, _ := old["api_key"].(string)
			auth, _ := old["auth"].(string)
			headers, _ := old["headers"].(map[string]any)
			if strings.EqualFold(strings.TrimSpace(auth), "chatgpt") || len(headers) != 0 {
				return fmt.Errorf("create a separate provider for a new URL when using ChatGPT or custom headers")
			}
			if key != "" && strings.TrimSpace(p.APIKey) == "" {
				return fmt.Errorf("enter a new key or remove the saved key before changing the provider URL")
			}
		}
	}
	entry["base_url"] = p.BaseURL
	if p.APIKey != "" {
		entry["api_key"] = p.APIKey
	}
	if p.Auth != "" {
		entry["auth"] = p.Auth
	}
	if p.MaxParallel > 0 {
		entry["max_parallel"] = p.MaxParallel
	} else {
		delete(entry, "max_parallel")
	}
	if p.Headers != nil {
		entry["headers"] = p.Headers
	}
	if p.Models != nil {
		entry["models"] = modelsToMap(p.Models)
	}
	providers[name] = entry
	return writeGlobalDoc(doc, path)
}

func UpsertGlobalModel(provider, model string, m Model) error {
	provider = strings.TrimSpace(strings.ToLower(provider))
	model = strings.TrimSpace(model)
	if provider == "" || model == "" {
		return fmt.Errorf("provider and model are required")
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	providers := ensureMap(doc, "providers")
	entry, ok := providers[provider].(map[string]any)
	if !ok {
		return fmt.Errorf("provider %q not found", provider)
	}
	models := ensureMap(entry, "models")
	// Preserve per-model settings that aren't part of the editor (effort_map).
	item := ensureMap(models, model)
	item["context"] = m.Context
	item["max_output"] = m.MaxOutput
	item["capabilities"] = map[string]any{
		"tools":     m.Capabilities.Tools,
		"reasoning": m.Capabilities.Reasoning,
		"effort":    m.Capabilities.Effort,
	}
	entry["models"] = models
	providers[provider] = entry
	return writeGlobalDoc(doc, path)
}

func SetGlobalKey(provider, key string) error {
	provider = strings.TrimSpace(strings.ToLower(provider))
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	providers := ensureMap(doc, "providers")
	entry, ok := providers[provider].(map[string]any)
	if !ok {
		return fmt.Errorf("provider %q not found", provider)
	}
	if strings.TrimSpace(key) == "" {
		delete(entry, "api_key")
	} else {
		entry["api_key"] = strings.TrimSpace(key)
	}
	providers[provider] = entry
	return writeGlobalDoc(doc, path)
}

// CheckModelRemoval checks the whole provider when model is empty. Never
// silently redirect prompts or code to a different provider on deletion.
func (c *Config) CheckModelRemoval(provider, model string) error {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "ollama" && model != "" && len(c.Providers[provider].Models) == 1 {
		return fmt.Errorf("Ollama needs at least one configured model; add another model first")
	}
	for name, profile := range c.Profiles {
		refs := []string{profile.Agent.Model, profile.Master.Model}
		for _, w := range profile.Workers {
			refs = append(refs, w.Model, w.RetryModel)
		}
		for _, ref := range refs {
			p, id, ok := strings.Cut(ref, "/")
			if ok && p == provider && (model == "" || id == model) {
				return fmt.Errorf("model %q is used by profile %q; switch it before deleting", ref, name)
			}
		}
	}
	return nil
}

func DeleteGlobalProvider(name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	if name == "ollama" {
		return fmt.Errorf("provider \"ollama\" is built in and cannot be removed")
	}
	cfg, err := LoadGlobalOnly()
	if err != nil {
		return err
	}
	if err := cfg.CheckModelRemoval(name, ""); err != nil {
		return err
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	providers := ensureMap(doc, "providers")
	delete(providers, name)
	return writeGlobalDoc(doc, path)
}

func DeleteGlobalModel(provider, model string) error {
	provider = strings.ToLower(strings.TrimSpace(provider))
	cfg, err := LoadGlobalOnly()
	if err != nil {
		return err
	}
	if err := cfg.CheckModelRemoval(provider, model); err != nil {
		return err
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	providers := ensureMap(doc, "providers")
	entry, ok := providers[strings.ToLower(provider)].(map[string]any)
	if !ok {
		return fmt.Errorf("provider %q not found", provider)
	}
	models := ensureMap(entry, "models")
	delete(models, model)
	entry["models"] = models
	providers[strings.ToLower(provider)] = entry
	return writeGlobalDoc(doc, path)
}

// LoadGlobalRaw loads the global config without expanding environment
// placeholders, so editing settings never writes expanded secrets back.
func LoadGlobalRaw() (*Config, error) {
	cfg := Default()
	b, err := os.ReadFile(GlobalPath())
	if err != nil {
		if os.IsNotExist(err) {
			ensureOllamaProvider(&cfg)
			return &cfg, nil
		}
		return nil, err
	}
	if err := cfg.decodeLayer(b, false); err != nil {
		return nil, err
	}
	ensureOllamaProvider(&cfg)
	cfg.Path = GlobalPath()
	return &cfg, nil
}

// LoadGlobalOnly loads just ~/.config/conclave/config.yaml.
func LoadGlobalOnly() (*Config, error) {
	cfg, err := LoadGlobalRaw()
	if err != nil {
		return nil, err
	}
	cfg.expandEnv()
	return cfg, nil
}

func MaskKey(key string) string {
	key = strings.TrimSpace(key)
	if key == "" {
		return ""
	}
	if len(key) <= 8 {
		return "••••"
	}
	return key[:4] + "••••" + key[len(key)-4:]
}

func UpsertGlobalProfile(name string, profile Profile) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("profile name is required")
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	profiles := ensureMap(doc, "profiles")
	// Round-trip through YAML to get the same shape as the config file.
	b, err := yaml.Marshal(map[string]any{"profile": profile})
	if err != nil {
		return err
	}
	var wrapper map[string]any
	if err := yaml.Unmarshal(b, &wrapper); err != nil {
		return err
	}
	entry, _ := wrapper["profile"].(map[string]any)
	if entry == nil {
		entry = map[string]any{}
	}
	profiles[name] = entry
	return writeGlobalDoc(doc, path)
}

func DeleteGlobalProfile(name string) error {
	// The default profile is the fallback when a workspace profile is missing.
	// Keep it in place so deleting another profile cannot break workspaces.
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("profile name is required")
	}
	cfg, err := LoadGlobalOnly()
	if err != nil {
		return err
	}
	if _, ok := cfg.Profiles[name]; !ok {
		return fmt.Errorf("profile %q not found", name)
	}
	if name == cfg.DefaultProfile {
		return fmt.Errorf("profile %q is the default and cannot be deleted; set another default profile first", name)
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	profiles := ensureMap(doc, "profiles")
	delete(profiles, name)
	return writeGlobalDoc(doc, path)
}

func UpsertGlobalMCP(name string, srv MCPServer) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("MCP server name is required")
	}
	typ := strings.ToLower(strings.TrimSpace(srv.Type))
	switch typ {
	case "", "stdio", "local":
		typ = "stdio"
	case "http", "remote", "sse":
		typ = "http"
	default:
		return fmt.Errorf("MCP transport %q must be stdio or http", srv.Type)
	}
	// Rebuild the entry instead of editing the old map so switching transports
	// or clearing headers/environment removes stale fields.
	entry := map[string]any{"type": typ}
	switch typ {
	case "stdio":
		if len(srv.Command) == 0 || strings.TrimSpace(srv.Command[0]) == "" {
			return fmt.Errorf("command is required for a stdio MCP server")
		}
		entry["command"] = srv.Command
		if env := cleanStringMap(srv.Env); len(env) > 0 {
			entry["environment"] = env
		}
	case "http":
		rawURL := strings.TrimSpace(srv.URL)
		if err := validateBaseURL(rawURL); err != nil {
			return fmt.Errorf("MCP server URL: %w", err)
		}
		entry["url"] = rawURL
		if headers := cleanStringMap(srv.Headers); len(headers) > 0 {
			entry["headers"] = headers
		}
	}
	if srv.Enabled != nil {
		entry["enabled"] = *srv.Enabled
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	servers := ensureMap(doc, "mcp")
	servers[name] = entry
	return writeGlobalDoc(doc, path)
}

func DeleteGlobalMCP(name string) error {
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	servers := ensureMap(doc, "mcp")
	delete(servers, strings.TrimSpace(name))
	return writeGlobalDoc(doc, path)
}

func SetGlobalSearch(s SearchConfig) error {
	provider := strings.ToLower(strings.TrimSpace(s.Provider))
	switch provider {
	case "tavily", "brave", "searxng", "exa":
	case "":
		return fmt.Errorf("search provider is required")
	default:
		return fmt.Errorf("unknown search provider %q", s.Provider)
	}
	baseURL := strings.TrimSpace(s.BaseURL)
	if provider == "searxng" {
		if err := validateBaseURL(baseURL); err != nil {
			return fmt.Errorf("SearXNG base URL: %w", err)
		}
	}
	maxResults := s.MaxResults
	if maxResults <= 0 {
		maxResults = 5
	}
	if maxResults > 20 {
		return fmt.Errorf("max results must be between 1 and 20")
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	entry := ensureMap(doc, "search")
	previous, _ := entry["provider"].(string)
	if previous == "" {
		previous = "tavily"
	}
	if !strings.EqualFold(previous, provider) || provider == "searxng" {
		delete(entry, "api_key")
	}
	entry["provider"] = provider
	if provider != "searxng" && strings.TrimSpace(s.APIKey) != "" {
		entry["api_key"] = strings.TrimSpace(s.APIKey)
	}
	if provider == "searxng" {
		entry["base_url"] = baseURL
	} else {
		delete(entry, "base_url")
	}
	entry["max_results"] = maxResults
	return writeGlobalDoc(doc, path)
}

func ClearGlobalSearchKey() error {
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	entry := ensureMap(doc, "search")
	delete(entry, "api_key")
	return writeGlobalDoc(doc, path)
}

// SetWorkspaceProfile stores the profile used by this workspace in the project
// config. An empty name clears the override and falls back to default_profile.
func SetWorkspaceProfile(cwd, name string) error {
	doc, path, err := readProjectDoc(cwd)
	if err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		delete(doc, "workspace_profile")
	} else {
		doc["workspace_profile"] = name
	}
	return writeProjectDoc(path, doc)
}

// WorkspaceProfileOverrides returns profile names defined in the project
// config. Those profiles replace same-named global profiles for this workspace.
func WorkspaceProfileOverrides(cwd string) []string {
	b, err := os.ReadFile(ProjectPath(cwd))
	if err != nil {
		return nil
	}
	var raw struct {
		Profiles map[string]Profile `yaml:"profiles"`
	}
	if err := yaml.Unmarshal(b, &raw); err != nil {
		return nil
	}
	names := make([]string, 0, len(raw.Profiles))
	for name := range raw.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// UpsertWorkspaceProfile saves a profile override into the project config.
func UpsertWorkspaceProfile(cwd, name string, profile Profile) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("profile name is required")
	}
	doc, path, err := readProjectDoc(cwd)
	if err != nil {
		return err
	}
	b, err := yaml.Marshal(map[string]any{"profile": profile})
	if err != nil {
		return err
	}
	var wrapper map[string]any
	if err := yaml.Unmarshal(b, &wrapper); err != nil {
		return err
	}
	entry, _ := wrapper["profile"].(map[string]any)
	if entry == nil {
		entry = map[string]any{}
	}
	profiles := ensureMap(doc, "profiles")
	profiles[name] = entry
	return writeProjectDoc(path, doc)
}

func DeleteWorkspaceProfile(cwd, name string) error {
	doc, path, err := readProjectDoc(cwd)
	if err != nil {
		return err
	}
	profiles, ok := doc["profiles"].(map[string]any)
	if !ok {
		return fmt.Errorf("profile %q has no workspace override", name)
	}
	name = strings.TrimSpace(name)
	if _, ok := profiles[name]; !ok {
		return fmt.Errorf("profile %q has no workspace override", name)
	}
	delete(profiles, name)
	if len(profiles) == 0 {
		delete(doc, "profiles")
	} else {
		doc["profiles"] = profiles
	}
	return writeProjectDoc(path, doc)
}

func SetGlobalDefaultProfile(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return fmt.Errorf("profile name is required")
	}
	cfg, err := LoadGlobalOnly()
	if err != nil {
		return err
	}
	if _, ok := cfg.Profiles[name]; !ok {
		return fmt.Errorf("profile %q not found", name)
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	doc["default_profile"] = name
	return writeGlobalDoc(doc, path)
}

func SetGlobalServerAddress(address string) error {
	address = strings.TrimSpace(address)
	if address == "" {
		return fmt.Errorf("listen address is required")
	}
	_, portText, err := net.SplitHostPort(address)
	if err != nil {
		return fmt.Errorf("listen address must be HOST:PORT, for example 127.0.0.1:8787")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 || port > 65535 {
		return fmt.Errorf("listen port must be between 1 and 65535")
	}
	doc, path, err := readGlobalDoc()
	if err != nil {
		return err
	}
	entry := ensureMap(doc, "server")
	entry["address"] = address
	return writeGlobalDoc(doc, path)
}

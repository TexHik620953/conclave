package llm

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/texhik/conclave/internal/config"
)

const (
	chatgptIssuer          = "https://auth.openai.com"
	chatgptResource        = "https://api.openai.com/v1"
	chatgptDynamicClientID = "dynamic_agent_client"
	chatgptPlanScope       = "chatgpt.tokens.use.direct"
	chatgptScopes          = "openid profile email offline_access resource.invoke chatgpt.tokens.use.direct"
	chatgptCallbackPath    = "/auth/callback"
	chatgptLoginTimeout    = 10 * time.Minute
	chatgptRefreshSkew     = 90 * time.Second
	chatgptMaxTokenBytes   = 65536
)

var (
	chatgptAuthorizeEndpoint = "https://auth.openai.com/api/accounts/authorize"
	chatgptTokenEndpoint     = "https://auth.openai.com/api/accounts/oauth/token"
	chatgptJWKSEndpoint      = "https://auth.openai.com/.well-known/jwks.json"
	chatgptDiscoveryEndpoint = "https://auth.openai.com/.well-known/openid-configuration"
	chatgptCallbackAddress   = "127.0.0.1:1455"
	chatgptHTTPClient        = &http.Client{Timeout: 30 * time.Second}
	chatgptAuthMu            sync.Mutex
	chatgptJWKSMu            sync.Mutex
	chatgptJWKSCache         []chatgptJWK
	chatgptJWKSCacheAt       time.Time
)

type ChatGPTCredentials struct {
	Email        string   `json:"email,omitempty"`
	Issuer       string   `json:"issuer"`
	Subject      string   `json:"subject,omitempty"`
	ClientID     string   `json:"client_id,omitempty"`
	HostID       string   `json:"ext_agent_host_id,omitempty"`
	IDToken      string   `json:"id_token,omitempty"`
	AccessToken  string   `json:"access_token,omitempty"`
	RefreshToken string   `json:"refresh_token,omitempty"`
	TokenType    string   `json:"token_type,omitempty"`
	ExpiresIn    int      `json:"expires_in,omitempty"`
	Scopes       []string `json:"scopes,omitempty"`
	SavedAt      string   `json:"saved_at,omitempty"`
	ExpiresAt    string   `json:"expires_at,omitempty"`
}

type ChatGPTStatus struct {
	Authenticated bool   `json:"authenticated"`
	Email         string `json:"email,omitempty"`
	Subject       string `json:"subject,omitempty"`
	PlanUsage     bool   `json:"plan_usage"`
	ExpiresAt     string `json:"expires_at,omitempty"`
}

func ChatGPTAuthPath() string {
	return filepath.Join(config.GlobalDir(), "openai-auth.json")
}

func LoadChatGPTCredentials() (*ChatGPTCredentials, error) {
	b, err := os.ReadFile(ChatGPTAuthPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var creds ChatGPTCredentials
	if err := json.Unmarshal(b, &creds); err != nil {
		return nil, fmt.Errorf("parse OpenAI login credentials: %w", err)
	}
	return &creds, nil
}

func saveChatGPTCredentials(creds *ChatGPTCredentials) error {
	path := ChatGPTAuthPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(creds, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	_ = os.Chmod(tmp, 0o600)
	return os.Rename(tmp, path)
}

func CurrentChatGPTStatus() ChatGPTStatus {
	chatgptAuthMu.Lock()
	defer chatgptAuthMu.Unlock()
	creds, err := LoadChatGPTCredentials()
	if err != nil || creds == nil {
		return ChatGPTStatus{}
	}
	st := ChatGPTStatus{
		Email: creds.Email, Subject: creds.Subject, ExpiresAt: creds.ExpiresAt,
		PlanUsage: hasScope(creds.Scopes, chatgptPlanScope),
	}
	st.Authenticated = creds.AccessToken != "" || creds.RefreshToken != ""
	return st
}

func hasScope(scopes []string, want string) bool {
	for _, scope := range scopes {
		if scope == want {
			return true
		}
	}
	return false
}

func openSystemBrowser(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", target)
	case "darwin":
		cmd = exec.Command("open", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

// OpenBrowser opens a URL in the system browser.
func OpenBrowser(target string) error { return openSystemBrowser(target) }

type chatgptCallbackResult struct {
	code        string
	state       string
	clientID    string
	scope       string
	errCode     string
	errorDetail string
}

type ChatGPTLogin struct {
	AuthURL string

	mu             sync.Mutex
	listener       net.Listener
	server         *http.Server
	result         chan chatgptCallbackResult
	state          string
	verifier       string
	nonce          string
	redirectURI    string
	newReg         bool
	existingClient string
	closed         bool
	once           sync.Once
}

func randomToken(bytes int) (string, error) {
	b := make([]byte, bytes)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func newUUIDv4() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func BeginChatGPTLogin() (*ChatGPTLogin, error) {
	chatgptAuthMu.Lock()
	creds, err := LoadChatGPTCredentials()
	chatgptAuthMu.Unlock()
	if err != nil {
		return nil, err
	}
	if creds == nil {
		creds = &ChatGPTCredentials{Issuer: chatgptIssuer}
	}
	if creds.Issuer == "" {
		creds.Issuer = chatgptIssuer
	}
	if creds.HostID == "" {
		creds.HostID = "urn:uuid:" + newUUIDv4()
		if err := saveChatGPTCredentials(creds); err != nil {
			return nil, err
		}
	}
	ln, err := net.Listen("tcp", chatgptCallbackAddress)
	if err != nil {
		ln, err = net.Listen("tcp", "127.0.0.1:0")
	}
	if err != nil {
		return nil, fmt.Errorf("start OpenAI login callback listener: %w", err)
	}
	state, err := randomToken(32)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	verifier, err := randomToken(64)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	nonce, err := randomToken(32)
	if err != nil {
		_ = ln.Close()
		return nil, err
	}
	digest := sha256.Sum256([]byte(verifier))
	redirectURI := "http://" + ln.Addr().String() + chatgptCallbackPath
	existingClient := strings.TrimSpace(creds.ClientID)
	newReg := existingClient == ""
	clientID := existingClient
	if newReg {
		clientID = chatgptDynamicClientID
	}
	params := url.Values{
		"client_id":             {clientID},
		"redirect_uri":          {redirectURI},
		"response_type":         {"code"},
		"scope":                 {chatgptScopes},
		"resource":              {chatgptResource},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge_method": {"S256"},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(digest[:])},
		"ext_agent_host_id":     {creds.HostID},
	}
	if newReg {
		params.Set("agent_name_hint", "Conclave")
	} else {
		if creds.IDToken != "" {
			params.Set("id_token_hint", creds.IDToken)
		}
		if creds.Email != "" {
			params.Set("login_hint", creds.Email)
		}
	}
	login := &ChatGPTLogin{
		AuthURL:  chatgptAuthorizeEndpoint + "?" + params.Encode(),
		listener: ln, result: make(chan chatgptCallbackResult, 1),
		state: state, verifier: verifier, nonce: nonce, redirectURI: redirectURI,
		newReg: newReg, existingClient: existingClient,
	}
	mux := http.NewServeMux()
	mux.HandleFunc(chatgptCallbackPath, func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		res := chatgptCallbackResult{
			code: q.Get("code"), state: q.Get("state"), clientID: q.Get("client_id"),
			scope: q.Get("scope"), errCode: q.Get("error"), errorDetail: q.Get("error_description"),
		}
		if res.errCode == "" && res.state != login.state {
			res.errCode = "invalid_state"
			res.errorDetail = "The login callback state did not match this request."
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if res.errCode != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>ChatGPT login</title><body><h3>ChatGPT login failed</h3><p>You can close this tab and return to Conclave.</p></body>`)
		} else {
			_, _ = io.WriteString(w, `<!doctype html><meta charset="utf-8"><title>ChatGPT login</title><body><h3>ChatGPT login received</h3><p>You can close this tab and return to Conclave.</p></body>`)
		}
		login.once.Do(func() { login.result <- res })
	})
	login.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = login.server.Serve(ln) }()
	return login, nil
}

func (l *ChatGPTLogin) Close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return
	}
	l.closed = true
	if l.server != nil {
		_ = l.server.Close()
	} else if l.listener != nil {
		_ = l.listener.Close()
	}
}

type chatgptTokenResponse struct {
	AccessToken      string `json:"access_token"`
	RefreshToken     string `json:"refresh_token"`
	IDToken          string `json:"id_token"`
	TokenType        string `json:"token_type"`
	ExpiresIn        int    `json:"expires_in"`
	Scope            string `json:"scope"`
	EarliestRefresh  string `json:"earliest_refresh_at"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (l *ChatGPTLogin) Wait(ctx context.Context) (*ChatGPTCredentials, error) {
	defer l.Close()
	ctx, cancel := context.WithTimeout(ctx, chatgptLoginTimeout)
	defer cancel()
	var cb chatgptCallbackResult
	select {
	case cb = <-l.result:
	case <-ctx.Done():
		return nil, fmt.Errorf("OpenAI login timed out or was cancelled: %w", ctx.Err())
	}
	if cb.errCode != "" {
		msg := cb.errCode
		if cb.errorDetail != "" {
			msg += ": " + cb.errorDetail
		}
		if cb.errCode == "access_denied" {
			msg += " (ChatGPT plan usage permission was declined; sign in again and approve it)"
		}
		return nil, fmt.Errorf("OpenAI login failed: %s", msg)
	}
	if cb.code == "" {
		return nil, errors.New("OpenAI login callback did not include a code")
	}
	clientID := l.existingClient
	if l.newReg {
		if cb.clientID == "" || cb.clientID == chatgptDynamicClientID {
			return nil, errors.New("OpenAI registration did not return an issued client_id; try signing in again")
		}
		clientID = cb.clientID
	} else if cb.clientID != "" && cb.clientID != l.existingClient {
		return nil, errors.New("OpenAI login returned a different client_id than the saved registration")
	}
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {clientID},
		"code":          {cb.code},
		"code_verifier": {l.verifier},
		"redirect_uri":  {l.redirectURI},
		"resource":      {chatgptResource},
	}
	tok, err := postChatGPTToken(ctx, form)
	if err != nil {
		return nil, err
	}
	if tok.AccessToken == "" {
		return nil, errors.New("OpenAI token response did not include an access_token")
	}
	if tok.IDToken == "" {
		return nil, errors.New("OpenAI token response did not include an id_token")
	}
	claims, err := verifyChatGPTIDToken(ctx, tok.IDToken, clientID, l.nonce)
	if err != nil {
		return nil, err
	}
	scopeText := tok.Scope
	if strings.TrimSpace(scopeText) == "" {
		scopeText = cb.scope
	}
	scopes := strings.Fields(scopeText)
	sort.Strings(scopes)
	now := time.Now().UTC()
	expiresIn := tok.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	chatgptAuthMu.Lock()
	existing, _ := LoadChatGPTCredentials()
	if existing == nil {
		existing = &ChatGPTCredentials{HostID: "urn:uuid:" + newUUIDv4()}
	}
	existing.Issuer = chatgptIssuer
	existing.Email = stringClaim(claims, "email")
	if existing.Email == "" {
		// keep any previous verified label only when the new token omits email
		existing.Email = ""
	}
	existing.Subject = stringClaim(claims, "sub")
	existing.ClientID = clientID
	if existing.HostID == "" {
		existing.HostID = "urn:uuid:" + newUUIDv4()
	}
	existing.IDToken = tok.IDToken
	existing.AccessToken = tok.AccessToken
	existing.RefreshToken = tok.RefreshToken
	existing.TokenType = tok.TokenType
	existing.ExpiresIn = expiresIn
	existing.Scopes = scopes
	existing.SavedAt = now.Format(time.RFC3339)
	existing.ExpiresAt = now.Add(time.Duration(expiresIn) * time.Second).Format(time.RFC3339)
	err = saveChatGPTCredentials(existing)
	chatgptAuthMu.Unlock()
	if err != nil {
		return nil, err
	}
	if !hasScope(scopes, chatgptPlanScope) {
		return existing, fmt.Errorf("ChatGPT plan usage permission was not granted; sign in again and approve plan usage, or configure an API key provider instead")
	}
	return existing, nil
}

func postChatGPTToken(ctx context.Context, form url.Values) (*chatgptTokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, chatgptTokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := chatgptHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	var tok chatgptTokenResponse
	_ = json.Unmarshal(body, &tok)
	if resp.StatusCode >= 300 {
		detail := strings.TrimSpace(string(body))
		if tok.Error != "" {
			detail = tok.Error
			if tok.ErrorDescription != "" {
				detail += ": " + tok.ErrorDescription
			}
		}
		return nil, fmt.Errorf("OpenAI token endpoint HTTP %d: %s", resp.StatusCode, detail)
	}
	if tok.Error != "" {
		detail := tok.Error
		if tok.ErrorDescription != "" {
			detail += ": " + tok.ErrorDescription
		}
		return nil, fmt.Errorf("OpenAI token endpoint: %s", detail)
	}
	return &tok, nil
}

func refreshChatGPTLocked(ctx context.Context, creds *ChatGPTCredentials) (*ChatGPTCredentials, error) {
	if creds == nil || creds.RefreshToken == "" || creds.ClientID == "" {
		return nil, errors.New("ChatGPT session expired; run `conclave login openai` again")
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"client_id":     {creds.ClientID},
		"refresh_token": {creds.RefreshToken},
		"resource":      {chatgptResource},
	}
	tok, err := postChatGPTToken(ctx, form)
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "invalid_grant") || strings.Contains(lower, "invalid_refresh_token") ||
			strings.Contains(lower, "token_expired") || strings.Contains(lower, "refresh_token_expired") ||
			strings.Contains(lower, "refresh_token_invalidated") || strings.Contains(lower, "refresh_token_reused") {
			creds.AccessToken, creds.RefreshToken, creds.IDToken = "", "", ""
			creds.Scopes, creds.ExpiresAt = nil, ""
			_ = saveChatGPTCredentials(creds)
			return nil, errors.New("ChatGPT session was revoked or expired; run `conclave login openai` again")
		}
		return nil, err
	}
	if tok.AccessToken == "" {
		return nil, errors.New("OpenAI refresh response did not include an access_token")
	}
	now := time.Now().UTC()
	expiresIn := tok.ExpiresIn
	if expiresIn <= 0 {
		expiresIn = 3600
	}
	creds.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		creds.RefreshToken = tok.RefreshToken
	}
	if tok.IDToken != "" {
		creds.IDToken = tok.IDToken
	}
	if tok.TokenType != "" {
		creds.TokenType = tok.TokenType
	}
	creds.ExpiresIn = expiresIn
	if strings.TrimSpace(tok.Scope) != "" {
		creds.Scopes = strings.Fields(tok.Scope)
		sort.Strings(creds.Scopes)
	}
	creds.SavedAt = now.Format(time.RFC3339)
	creds.ExpiresAt = now.Add(time.Duration(expiresIn) * time.Second).Format(time.RFC3339)
	if err := saveChatGPTCredentials(creds); err != nil {
		return nil, err
	}
	return creds, nil
}

func credentialsNeedRefresh(creds *ChatGPTCredentials) bool {
	if creds == nil || creds.AccessToken == "" {
		return true
	}
	expires := time.Time{}
	if creds.ExpiresAt != "" {
		expires, _ = time.Parse(time.RFC3339, creds.ExpiresAt)
	}
	if expires.IsZero() && creds.SavedAt != "" && creds.ExpiresIn > 0 {
		if saved, err := time.Parse(time.RFC3339, creds.SavedAt); err == nil {
			expires = saved.Add(time.Duration(creds.ExpiresIn) * time.Second)
		}
	}
	if expires.IsZero() {
		return false
	}
	return time.Now().Add(chatgptRefreshSkew).After(expires)
}

// ChatGPTAccessToken returns a valid OAuth access token for ChatGPT plan usage.
func ChatGPTAccessToken(ctx context.Context) (string, error) {
	chatgptAuthMu.Lock()
	defer chatgptAuthMu.Unlock()
	creds, err := LoadChatGPTCredentials()
	if err != nil {
		return "", err
	}
	if creds == nil || (creds.AccessToken == "" && creds.RefreshToken == "") {
		return "", errors.New("not signed in to OpenAI; run `conclave login openai` or click Sign in with ChatGPT in Config")
	}
	if len(creds.Scopes) > 0 && !hasScope(creds.Scopes, chatgptPlanScope) {
		return "", errors.New("ChatGPT plan usage permission is missing; sign in with ChatGPT again and approve plan usage")
	}
	if credentialsNeedRefresh(creds) {
		creds, err = refreshChatGPTLocked(ctx, creds)
		if err != nil {
			return "", err
		}
	}
	if creds.AccessToken == "" {
		return "", errors.New("OpenAI login did not produce an access token; sign in again")
	}
	return creds.AccessToken, nil
}

// RefreshChatGPTAccessToken forces a refresh, for example after HTTP 401.
func RefreshChatGPTAccessToken(ctx context.Context) (string, error) {
	chatgptAuthMu.Lock()
	defer chatgptAuthMu.Unlock()
	creds, err := LoadChatGPTCredentials()
	if err != nil {
		return "", err
	}
	creds, err = refreshChatGPTLocked(ctx, creds)
	if err != nil {
		return "", err
	}
	return creds.AccessToken, nil
}

func LogoutChatGPT(ctx context.Context) error {
	chatgptAuthMu.Lock()
	defer chatgptAuthMu.Unlock()
	creds, err := LoadChatGPTCredentials()
	if err != nil || creds == nil {
		return err
	}
	if creds.RefreshToken != "" && creds.ClientID != "" {
		revoke := chatgptRevocationEndpoint(ctx)
		if revoke != "" {
			form := url.Values{
				"token": {creds.RefreshToken}, "token_type_hint": {"refresh_token"},
				"client_id": {creds.ClientID},
			}
			reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			req, _ := http.NewRequestWithContext(reqCtx, http.MethodPost, revoke, strings.NewReader(form.Encode()))
			if req != nil {
				req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
				if resp, rerr := chatgptHTTPClient.Do(req); rerr == nil {
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
			}
			cancel()
		}
	}
	creds.AccessToken, creds.RefreshToken, creds.IDToken = "", "", ""
	creds.Scopes, creds.ExpiresAt = nil, ""
	return saveChatGPTCredentials(creds)
}

func chatgptRevocationEndpoint(ctx context.Context) string {
	reqCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, chatgptDiscoveryEndpoint, nil)
	if err != nil {
		return ""
	}
	resp, err := chatgptHTTPClient.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return ""
	}
	var doc struct {
		RevocationEndpoint string `json:"revocation_endpoint"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc) != nil {
		return ""
	}
	return doc.RevocationEndpoint
}

type chatgptJWK struct {
	Kty    string   `json:"kty"`
	Kid    string   `json:"kid"`
	Alg    string   `json:"alg"`
	Use    string   `json:"use"`
	KeyOps []string `json:"key_ops"`
	N      string   `json:"n"`
	E      string   `json:"e"`
}

func chatGPTJWTClaims(token string) (header map[string]any, claims map[string]any, signing string, signature []byte, err error) {
	if len(token) > chatgptMaxTokenBytes {
		return nil, nil, "", nil, errors.New("ID token is too large")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, nil, "", nil, errors.New("invalid ID token format")
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, nil, "", nil, err
	}
	claimBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, nil, "", nil, err
	}
	signature, err = base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, nil, "", nil, err
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, nil, "", nil, err
	}
	dec := json.NewDecoder(strings.NewReader(string(claimBytes)))
	dec.UseNumber()
	if err := dec.Decode(&claims); err != nil {
		return nil, nil, "", nil, err
	}
	return header, claims, parts[0] + "." + parts[1], signature, nil
}

func chatgptSigningKey(kid string) (*rsa.PublicKey, error) {
	chatgptJWKSMu.Lock()
	defer chatgptJWKSMu.Unlock()
	now := time.Now()
	if len(chatgptJWKSCache) == 0 || now.Sub(chatgptJWKSCacheAt) > time.Hour {
		req, err := http.NewRequest(http.MethodGet, chatgptJWKSEndpoint, nil)
		if err != nil {
			return nil, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		resp, err := chatgptHTTPClient.Do(req.WithContext(ctx))
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("OpenAI JWKS HTTP %d", resp.StatusCode)
		}
		var doc struct {
			Keys []chatgptJWK `json:"keys"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&doc); err != nil {
			return nil, err
		}
		chatgptJWKSCache = doc.Keys
		chatgptJWKSCacheAt = now
	}
	var matches []chatgptJWK
	for _, key := range chatgptJWKSCache {
		if key.Kid == kid {
			matches = append(matches, key)
		}
	}
	if len(matches) != 1 {
		return nil, errors.New("unknown or ambiguous OpenAI signing key")
	}
	key := matches[0]
	if key.Kty != "RSA" || (key.Alg != "" && key.Alg != "RS256") || (key.Use != "" && key.Use != "sig") {
		return nil, errors.New("invalid OpenAI signing key")
	}
	if len(key.KeyOps) > 0 {
		ok := false
		for _, op := range key.KeyOps {
			if op == "verify" {
				ok = true
			}
		}
		if !ok {
			return nil, errors.New("OpenAI signing key cannot verify signatures")
		}
	}
	nb, err := base64.RawURLEncoding.DecodeString(key.N)
	if err != nil {
		return nil, err
	}
	eb, err := base64.RawURLEncoding.DecodeString(key.E)
	if err != nil {
		return nil, err
	}
	n := new(big.Int).SetBytes(nb)
	e := int(new(big.Int).SetBytes(eb).Int64())
	if n.BitLen() < 2048 || e < 3 {
		return nil, errors.New("OpenAI signing key is too small")
	}
	return &rsa.PublicKey{N: n, E: e}, nil
}

func verifyChatGPTIDToken(ctx context.Context, token, clientID, expectedNonce string) (map[string]any, error) {
	header, claims, signing, signature, err := chatGPTJWTClaims(token)
	if err != nil {
		return nil, fmt.Errorf("validate OpenAI ID token: %w", err)
	}
	if alg, _ := header["alg"].(string); alg != "RS256" {
		return nil, errors.New("validate OpenAI ID token: unsupported algorithm")
	}
	kid, _ := header["kid"].(string)
	if kid == "" {
		return nil, errors.New("validate OpenAI ID token: missing signing key id")
	}
	key, err := chatgptSigningKey(kid)
	if err != nil {
		return nil, fmt.Errorf("validate OpenAI ID token: %w", err)
	}
	digest := sha256.Sum256([]byte(signing))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature); err != nil {
		return nil, errors.New("validate OpenAI ID token: invalid signature")
	}
	if iss, _ := claims["iss"].(string); iss != chatgptIssuer {
		return nil, errors.New("validate OpenAI ID token: invalid issuer")
	}
	audOK := false
	audCount := 0
	switch aud := claims["aud"].(type) {
	case string:
		audCount = 1
		audOK = aud == clientID
	case []any:
		audCount = len(aud)
		for _, v := range aud {
			if s, _ := v.(string); s == clientID {
				audOK = true
			}
		}
	}
	if !audOK {
		return nil, errors.New("validate OpenAI ID token: invalid audience")
	}
	if azp, ok := claims["azp"]; ok {
		s, _ := azp.(string)
		if s != clientID {
			return nil, errors.New("validate OpenAI ID token: invalid authorized party")
		}
	} else if audCount > 1 {
		return nil, errors.New("validate OpenAI ID token: missing authorized party")
	}
	now := time.Now().Unix()
	exp, ok := numberClaim(claims, "exp")
	if !ok || exp <= now-5 {
		return nil, errors.New("validate OpenAI ID token: expired")
	}
	iat, ok := numberClaim(claims, "iat")
	if !ok || iat > now+5 {
		return nil, errors.New("validate OpenAI ID token: invalid issued-at time")
	}
	nonce, _ := claims["nonce"].(string)
	if nonce == "" || len(nonce) != len(expectedNonce) || subtle.ConstantTimeCompare([]byte(nonce), []byte(expectedNonce)) != 1 {
		return nil, errors.New("validate OpenAI ID token: invalid nonce")
	}
	if sub, _ := claims["sub"].(string); strings.TrimSpace(sub) == "" {
		return nil, errors.New("validate OpenAI ID token: missing subject")
	}
	if sid, ok := claims["sid"]; ok {
		if s, _ := sid.(string); strings.TrimSpace(s) == "" {
			return nil, errors.New("validate OpenAI ID token: invalid session id")
		}
	}
	return claims, nil
}

func numberClaim(claims map[string]any, key string) (int64, bool) {
	v, ok := claims[key]
	if !ok {
		return 0, false
	}
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case float64:
		return int64(n), true
	}
	return 0, false
}

func stringClaim(claims map[string]any, key string) string {
	s, _ := claims[key].(string)
	return s
}

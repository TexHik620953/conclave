package llm

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
)

func signTestIDToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]any{"alg": "RS256", "kid": "test-key", "typ": "JWT"})
	payload, _ := json.Marshal(claims)
	signing := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signing + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestChatGPTLoginRefreshModelsLogout(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var nonce string
	var tokenCalls int
	var refreshSeen string
	var revoked bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/jwks":
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]any{{
				"kty": "RSA", "kid": "test-key", "alg": "RS256", "use": "sig",
				"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
				"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
			}}})
		case "/token":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			switch r.Form.Get("grant_type") {
			case "authorization_code":
				tokenCalls++
				if r.Form.Get("client_id") != "oaiapp_test" || r.Form.Get("code") != "code-1" ||
					r.Form.Get("code_verifier") == "" || r.Form.Get("resource") != chatgptResource {
					t.Fatalf("code exchange form = %v", r.Form)
				}
				now := time.Now().Unix()
				idToken := signTestIDToken(t, key, map[string]any{
					"iss": chatgptIssuer, "aud": "oaiapp_test", "nonce": nonce, "sub": "user-1",
					"email": "u@example.com", "iat": now, "exp": now + 3600,
				})
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "access-1", "refresh_token": "refresh-1", "id_token": idToken,
					"token_type": "Bearer", "expires_in": 3600, "scope": chatgptScopes,
				})
			case "refresh_token":
				tokenCalls++
				refreshSeen = r.Form.Get("refresh_token")
				if r.Form.Get("client_id") != "oaiapp_test" || r.Form.Get("resource") != chatgptResource {
					t.Fatalf("refresh form = %v", r.Form)
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token": "access-2", "refresh_token": "refresh-2",
					"token_type": "Bearer", "expires_in": 3600, "scope": chatgptScopes,
				})
			default:
				t.Fatalf("unexpected grant_type %q", r.Form.Get("grant_type"))
			}
		case "/v1/models":
			if got := r.Header.Get("Authorization"); got != "Bearer access-2" {
				t.Fatalf("models authorization = %q", got)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"models": []map[string]any{
				{"slug": "gpt-6.2-sol", "display_name": "GPT-6.2 Sol"},
			}})
		case "/.well-known/openid-configuration":
			_ = json.NewEncoder(w).Encode(map[string]any{"revocation_endpoint": "http://" + r.Host + "/revoke"})
		case "/revoke":
			if err := r.ParseForm(); err != nil {
				t.Fatal(err)
			}
			revoked = r.Form.Get("token") == "refresh-2" && r.Form.Get("client_id") == "oaiapp_test"
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	oldToken, oldJWKS, oldDiscovery, oldCallback, oldClient := chatgptTokenEndpoint, chatgptJWKSEndpoint, chatgptDiscoveryEndpoint, chatgptCallbackAddress, chatgptHTTPClient
	t.Cleanup(func() {
		chatgptTokenEndpoint, chatgptJWKSEndpoint, chatgptDiscoveryEndpoint, chatgptCallbackAddress, chatgptHTTPClient = oldToken, oldJWKS, oldDiscovery, oldCallback, oldClient
	})
	chatgptTokenEndpoint = srv.URL + "/token"
	chatgptJWKSEndpoint = srv.URL + "/jwks"
	chatgptDiscoveryEndpoint = srv.URL + "/.well-known/openid-configuration"
	chatgptCallbackAddress = "127.0.0.1:0"
	chatgptHTTPClient = srv.Client()

	login, err := BeginChatGPTLogin()
	if err != nil {
		t.Fatal(err)
	}
	defer login.Close()
	authURL, err := url.Parse(login.AuthURL)
	if err != nil {
		t.Fatal(err)
	}
	q := authURL.Query()
	nonce = q.Get("nonce")
	if q.Get("client_id") != chatgptDynamicClientID || q.Get("agent_name_hint") != "Conclave" ||
		!strings.HasPrefix(q.Get("ext_agent_host_id"), "urn:uuid:") || q.Get("state") == "" || nonce == "" {
		t.Fatalf("authorize query = %v", q)
	}
	redirect := q.Get("redirect_uri")
	if !strings.HasPrefix(redirect, "http://127.0.0.1:") || !strings.HasSuffix(redirect, "/auth/callback") {
		t.Fatalf("redirect_uri = %q", redirect)
	}
	callbackURL := redirect + "?code=code-1&state=" + url.QueryEscape(q.Get("state")) +
		"&client_id=oaiapp_test&scope=" + url.QueryEscape(chatgptScopes)
	cbResp, err := http.Get(callbackURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = cbResp.Body.Close()
	creds, err := login.Wait(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if creds.Email != "u@example.com" || creds.Subject != "user-1" || creds.ClientID != "oaiapp_test" ||
		creds.AccessToken != "access-1" || creds.RefreshToken != "refresh-1" || !hasScope(creds.Scopes, chatgptPlanScope) {
		t.Fatalf("credentials = %#v", creds)
	}
	status := CurrentChatGPTStatus()
	if !status.Authenticated || !status.PlanUsage || status.Email != "u@example.com" {
		t.Fatalf("status = %#v", status)
	}
	token, err := ChatGPTAccessToken(context.Background())
	if err != nil || token != "access-1" {
		t.Fatalf("token = %q err=%v", token, err)
	}
	stored, err := LoadChatGPTCredentials()
	if err != nil {
		t.Fatal(err)
	}
	stored.ExpiresAt = time.Now().Add(-time.Minute).Format(time.RFC3339)
	if err := saveChatGPTCredentials(stored); err != nil {
		t.Fatal(err)
	}
	token, err = ChatGPTAccessToken(context.Background())
	if err != nil || token != "access-2" || refreshSeen != "refresh-1" {
		t.Fatalf("refreshed token = %q refreshSeen=%q err=%v", token, refreshSeen, err)
	}
	if tokenCalls != 2 {
		t.Fatalf("token calls = %d", tokenCalls)
	}
	models, err := ListModels(context.Background(), config.Provider{BaseURL: srv.URL + "/v1", Auth: "chatgpt"})
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 1 || models[0].ID != "gpt-6.2-sol" || models[0].Context != 1050000 || models[0].MaxOutput != 131072 {
		t.Fatalf("models = %#v", models)
	}
	if err := LogoutChatGPT(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !revoked {
		t.Fatal("refresh token was not revoked")
	}
	after, err := LoadChatGPTCredentials()
	if err != nil {
		t.Fatal(err)
	}
	if after.AccessToken != "" || after.RefreshToken != "" || after.ClientID != "oaiapp_test" {
		t.Fatalf("credentials after logout = %#v", after)
	}
	if CurrentChatGPTStatus().Authenticated {
		t.Fatal("still authenticated after logout")
	}
}

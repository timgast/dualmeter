package providers

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dualmeter/internal/dashboard"
)

func TestAccessTokenFromCredentialsFindsNestedValue(t *testing.T) {
	token, err := AccessTokenFromCredentials([]byte(`{"claudeAiOauth":{"accessToken":"secret-token"}}`))
	if err != nil {
		t.Fatalf("AccessTokenFromCredentials() error = %v", err)
	}
	if token != "secret-token" {
		t.Fatalf("token = %q, want nested access token", token)
	}
}

func TestClaudeRefreshUsesExistingRefreshTokenAndPersistsRotation(t *testing.T) {
	now := time.Unix(1785367732, 0)
	var persisted []byte
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost || request.Header.Get("Content-Type") != "application/json" {
			t.Fatalf("refresh request = %s content-type=%q", request.Method, request.Header.Get("Content-Type"))
		}
		body, err := io.ReadAll(request.Body)
		if err != nil {
			t.Fatal(err)
		}
		var requestBody struct {
			GrantType    string `json:"grant_type"`
			RefreshToken string `json:"refresh_token"`
			ClientID     string `json:"client_id"`
			Scope        string `json:"scope"`
		}
		if err := json.Unmarshal(body, &requestBody); err != nil {
			t.Fatal(err)
		}
		if requestBody.GrantType != "refresh_token" || requestBody.ClientID != claudeOAuthClientID || requestBody.RefreshToken != "old-refresh" || requestBody.Scope != "user:profile user:inference user:sessions:claude_code user:mcp_servers user:file_upload" {
			t.Fatalf("unexpected refresh grant: %+v", requestBody)
		}
		response.Header().Set("Content-Type", "application/json")
		_, _ = response.Write([]byte(`{"access_token":"new-access","refresh_token":"new-refresh","expires_in":3600,"refresh_token_expires_in":7200,"scope":"user:profile user:inference"}`))
	}))
	defer server.Close()

	credentials := claudeCredentialStore{
		data: []byte(`{"claudeAiOauth":{"accessToken":"old-access","refreshToken":"old-refresh","expiresAt":1785360000000,"refreshTokenExpiresAt":1786000000000,"subscriptionType":"pro"}}`),
		persist: func(_ context.Context, data []byte) error {
			persisted = append([]byte(nil), data...)
			return nil
		},
	}
	token, err := credentials.refresh(context.Background(), server.Client(), ClaudeOptions{OAuthTokenURL: server.URL}, now)
	if err != nil {
		t.Fatal(err)
	}
	if token != "new-access" {
		t.Fatalf("token = %q", token)
	}
	var document claudeOAuthDocument
	if err := json.Unmarshal(persisted, &document); err != nil {
		t.Fatal(err)
	}
	if document.ClaudeAIOAuth.AccessToken != "new-access" || document.ClaudeAIOAuth.RefreshToken != "new-refresh" {
		t.Fatalf("persisted OAuth tokens = %+v", document.ClaudeAIOAuth)
	}
	if document.ClaudeAIOAuth.ExpiresAt != now.Add(time.Hour).UnixMilli() || document.ClaudeAIOAuth.RefreshTokenExpiresAt != now.Add(2*time.Hour).UnixMilli() {
		t.Fatalf("persisted expiry = %+v", document.ClaudeAIOAuth)
	}
	if len(document.ClaudeAIOAuth.Scopes) != 2 || document.ClaudeAIOAuth.Scopes[0] != "user:profile" {
		t.Fatalf("persisted scopes = %+v", document.ClaudeAIOAuth.Scopes)
	}
}

func TestProbeClaudeRefreshesAfterUnauthorizedResponse(t *testing.T) {
	now := time.Unix(1785367732, 0)
	credentialPath := filepath.Join(t.TempDir(), "credentials.json")
	if err := os.WriteFile(credentialPath, []byte(`{"claudeAiOauth":{"accessToken":"revoked-access","refreshToken":"refresh","expiresAt":1785400000000,"refreshTokenExpiresAt":1786000000000}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var messageCalls int
	server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/token":
			response.Header().Set("Content-Type", "application/json")
			_, _ = response.Write([]byte(`{"access_token":"fresh-access","refresh_token":"refresh","expires_in":3600}`))
		case "/messages":
			messageCalls++
			if request.Header.Get("Authorization") != "Bearer fresh-access" {
				response.WriteHeader(http.StatusUnauthorized)
				return
			}
			response.Header().Set("anthropic-ratelimit-unified-5h-utilization", "0.25")
			response.Header().Set("anthropic-ratelimit-unified-5h-reset", "1785400000")
			response.WriteHeader(http.StatusOK)
		default:
			response.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()

	originalMessagesURL := anthropicMessagesURL
	anthropicMessagesURL = server.URL + "/messages"
	defer func() { anthropicMessagesURL = originalMessagesURL }()
	provider, err := ProbeClaude(context.Background(), server.Client(), ClaudeOptions{
		CredentialsPath: credentialPath,
		OAuthTokenURL:   server.URL + "/token",
	}, now)
	if err != nil {
		t.Fatal(err)
	}
	if !provider.Session.Available || provider.Session.UsedPercent != 25 || messageCalls != 2 {
		t.Fatalf("provider = %+v messageCalls=%d", provider, messageCalls)
	}
	data, err := os.ReadFile(credentialPath)
	if err != nil {
		t.Fatal(err)
	}
	if token, err := AccessTokenFromCredentials(data); err != nil || token != "fresh-access" {
		t.Fatalf("refreshed credential token = %q err=%v", token, err)
	}
}

func TestClaudeProviderFromHeaders(t *testing.T) {
	headers := make(http.Header)
	headers.Set("anthropic-ratelimit-unified-5h-utilization", "0.63")
	headers.Set("anthropic-ratelimit-unified-5h-reset", "1785205800")
	headers.Set("anthropic-ratelimit-unified-7d-utilization", "41")
	headers.Set("anthropic-ratelimit-unified-7d-reset", "1785600000")
	headers.Set("anthropic-ratelimit-unified-5h-status", "allowed")

	provider, err := ClaudeProviderFromHeaders(headers, time.Unix(1785199800, 0))
	if err != nil {
		t.Fatalf("ClaudeProviderFromHeaders() error = %v", err)
	}
	if !provider.Session.Available || provider.Session.UsedPercent != 63 || provider.Session.ResetsAt != 1785205800 {
		t.Fatalf("session = %+v", provider.Session)
	}
	if !provider.Weekly.Available || provider.Weekly.UsedPercent != 41 {
		t.Fatalf("weekly = %+v", provider.Weekly)
	}
	if provider.Status != dashboard.StateIdle {
		t.Fatalf("status = %q, want idle", provider.Status)
	}
}

func TestCodexProviderFromAppServer(t *testing.T) {
	payload := json.RawMessage(`{
      "rateLimits": {
        "limitName": "Pro",
        "primary": {"usedPercent": 27, "resetsAt": 1785210600},
        "secondary": {"usedPercent": "54", "resetsAt": "1785800000"}
      }
    }`)
	provider, err := CodexProviderFromAppServer(payload, "", time.Unix(1785199800, 0))
	if err != nil {
		t.Fatalf("CodexProviderFromAppServer() error = %v", err)
	}
	if provider.Session.UsedPercent != 27 || provider.Weekly.UsedPercent != 54 {
		t.Fatalf("usage windows = session %+v, weekly %+v", provider.Session, provider.Weekly)
	}
	if provider.LimitName != "Pro" {
		t.Fatalf("limit name = %q, want Pro", provider.LimitName)
	}
}

func TestCodexProviderMapsDurationAndResetCredits(t *testing.T) {
	payload := json.RawMessage(`{
      "rateLimits": {
        "limitName": "Pro",
        "primary": {"usedPercent": 16, "resetsAt": 1785814079, "windowDurationMins": 10080},
        "secondary": null
      },
      "rateLimitResetCredits": {"availableCount": 2}
    }`)
	provider, err := CodexProviderFromAppServer(payload, "", time.Unix(1785199800, 0))
	if err != nil {
		t.Fatalf("CodexProviderFromAppServer() error = %v", err)
	}
	if provider.Session.Available {
		t.Fatalf("session = %+v, want unavailable when Codex only reports a weekly window", provider.Session)
	}
	if !provider.Weekly.Available || provider.Weekly.UsedPercent != 16 || provider.Weekly.ResetsAt != 1785814079 {
		t.Fatalf("weekly = %+v", provider.Weekly)
	}
	if !provider.BankedResets.Available || provider.BankedResets.Count != 2 {
		t.Fatalf("banked resets = %+v", provider.BankedResets)
	}
}

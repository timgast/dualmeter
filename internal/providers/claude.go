package providers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"

	"dualmeter/internal/dashboard"
)

var anthropicMessagesURL = "https://api.anthropic.com/v1/messages"

// These values are the registered client and token endpoint used by Claude
// Code. The bridge refreshes only an existing local Claude Code session; it
// never creates, prints, or stores provider tokens in DualMeter configuration.
const (
	claudeOAuthClientID = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	claudeOAuthTokenURL = "https://platform.claude.com/v1/oauth/token"
	claudeOAuthBeta     = "oauth-2025-04-20"
	claudeRefreshSkew   = 5 * time.Minute
)

var claudeOAuthDefaultScopes = []string{
	"user:profile",
	"user:inference",
	"user:sessions:claude_code",
	"user:mcp_servers",
	"user:file_upload",
}

type ClaudeOptions struct {
	Model           string
	KeychainService string
	CredentialsPath string
	// OAuthTokenURL and OAuthClientID are test seams. Production uses Claude
	// Code's normal OAuth endpoint and registered client ID.
	OAuthTokenURL string
	OAuthClientID string
}

func ProbeClaude(ctx context.Context, client *http.Client, options ClaudeOptions, now time.Time) (dashboard.Provider, error) {
	credentials, err := loadClaudeCredentials(ctx, options)
	if err != nil {
		return dashboard.Provider{}, err
	}
	token, err := credentials.accessToken()
	if err != nil {
		return dashboard.Provider{}, err
	}
	if credentials.shouldRefresh(now) {
		token, err = credentials.refresh(ctx, client, options, now)
		if err != nil {
			return dashboard.Provider{}, err
		}
	}

	provider, err := probeClaudeWithToken(ctx, client, options, token, now)
	if !isClaudeUnauthorized(err) || !credentials.canRefresh(now) {
		return provider, err
	}
	// Refresh can also be required unexpectedly when a token was revoked before
	// its recorded expiry. Retry exactly once to avoid a polling loop.
	token, refreshErr := credentials.refresh(ctx, client, options, now)
	if refreshErr != nil {
		return dashboard.Provider{}, refreshErr
	}
	return probeClaudeWithToken(ctx, client, options, token, now)
}

type claudeHTTPError struct{ statusCode int }

func (err claudeHTTPError) Error() string {
	return fmt.Sprintf("Claude probe returned HTTP %d", err.statusCode)
}

func isClaudeUnauthorized(err error) bool {
	var probeError claudeHTTPError
	return errors.As(err, &probeError) && probeError.statusCode == http.StatusUnauthorized
}

func probeClaudeWithToken(ctx context.Context, client *http.Client, options ClaudeOptions, token string, now time.Time) (dashboard.Provider, error) {
	if options.Model == "" {
		options.Model = "claude-haiku-4-5-20251001"
	}
	body := strings.NewReader(fmt.Sprintf(`{"model":%q,"max_tokens":1,"messages":[{"role":"user","content":"usage probe"}]}`, options.Model))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, anthropicMessagesURL, body)
	if err != nil {
		return dashboard.Provider{}, fmt.Errorf("create Claude probe: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("anthropic-beta", claudeOAuthBeta)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "DualMeter/0.1")

	response, err := client.Do(req)
	if err != nil {
		return dashboard.Provider{}, fmt.Errorf("Claude probe request: %w", err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode >= 400 {
		return dashboard.Provider{}, claudeHTTPError{statusCode: response.StatusCode}
	}
	provider, err := ClaudeProviderFromHeaders(response.Header, now)
	if err != nil {
		return dashboard.Provider{}, err
	}
	provider.Model = options.Model
	return provider, nil
}

func ClaudeProviderFromHeaders(headers http.Header, now time.Time) (dashboard.Provider, error) {
	session, ok := usageWindowFromHeaders(headers, "anthropic-ratelimit-unified-5h")
	if !ok {
		return dashboard.Provider{}, errors.New("Claude rate-limit headers unavailable")
	}
	weekly, _ := usageWindowFromHeaders(headers, "anthropic-ratelimit-unified-7d")
	statusDetail := headers.Get("anthropic-ratelimit-unified-5h-status")
	status := dashboard.StateIdle
	if strings.Contains(strings.ToLower(statusDetail), "limit") || strings.Contains(strings.ToLower(statusDetail), "blocked") {
		status = dashboard.StateLimited
	}
	return dashboard.Provider{
		Health:       dashboard.HealthOK,
		Status:       status,
		StatusDetail: statusDetail,
		UpdatedAt:    now.Unix(),
		Session:      session,
		Weekly:       weekly,
	}, nil
}

func usageWindowFromHeaders(headers http.Header, prefix string) (dashboard.UsageWindow, bool) {
	value := headers.Get(prefix + "-utilization")
	if value == "" {
		return dashboard.UsageWindow{}, false
	}
	percent, err := parsePercent(value)
	if err != nil {
		return dashboard.UsageWindow{}, false
	}
	reset, _ := parseEpoch(headers.Get(prefix + "-reset"))
	return dashboard.UsageWindow{Available: true, UsedPercent: percent, ResetsAt: reset}, true
}

func parsePercent(value string) (int, error) {
	n, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return 0, fmt.Errorf("invalid usage percentage")
	}
	if n >= 0 && n <= 1 {
		n *= 100
	}
	return max(0, min(100, int(math.Round(n)))), nil
}

func parseEpoch(value string) (int64, error) {
	if value == "" {
		return 0, errors.New("reset time missing")
	}
	if n, err := strconv.ParseFloat(strings.TrimSpace(value), 64); err == nil {
		return int64(n), nil
	}
	for _, layout := range []string{time.RFC3339, http.TimeFormat} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.Unix(), nil
		}
	}
	return 0, errors.New("invalid reset time")
}

func ClaudeAccessToken(ctx context.Context, options ClaudeOptions) (string, error) {
	credentials, err := loadClaudeCredentials(ctx, options)
	if err != nil {
		return "", err
	}
	return credentials.accessToken()
}

type claudeCredentialStore struct {
	data    []byte
	persist func(context.Context, []byte) error
}

type claudeOAuthTokens struct {
	AccessToken           string   `json:"accessToken"`
	RefreshToken          string   `json:"refreshToken"`
	ExpiresAt             int64    `json:"expiresAt"`
	RefreshTokenExpiresAt int64    `json:"refreshTokenExpiresAt"`
	Scopes                []string `json:"scopes"`
}

type claudeOAuthDocument struct {
	ClaudeAIOAuth claudeOAuthTokens `json:"claudeAiOauth"`
}

type claudeOAuthRefreshResponse struct {
	AccessToken           string `json:"access_token"`
	RefreshToken          string `json:"refresh_token"`
	ExpiresIn             int64  `json:"expires_in"`
	RefreshTokenExpiresIn int64  `json:"refresh_token_expires_in"`
	Scope                 string `json:"scope"`
}

var keychainAccountPattern = regexp.MustCompile(`"acct"<blob>="([^"]*)"`)

func loadClaudeCredentials(ctx context.Context, options ClaudeOptions) (claudeCredentialStore, error) {
	if options.CredentialsPath != "" {
		return loadClaudeCredentialsFile(options.CredentialsPath)
	}
	legacy := filepath.Join(homeDir(), ".claude", ".credentials.json")
	if credentials, err := loadClaudeCredentialsFile(legacy); err == nil {
		return credentials, nil
	}
	if runtime.GOOS != "darwin" {
		return claudeCredentialStore{}, errors.New("Claude credentials were not found")
	}
	service := options.KeychainService
	if service == "" {
		service = "Claude Code-credentials"
	}
	data, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", service, "-w").Output()
	if err != nil {
		return claudeCredentialStore{}, errors.New("Claude Keychain credential unavailable")
	}
	if _, err := AccessTokenFromCredentials(data); err != nil {
		return claudeCredentialStore{}, errors.New("Claude Keychain credential malformed")
	}
	return claudeCredentialStore{
		data: data,
		persist: func(refreshContext context.Context, refreshed []byte) error {
			return updateClaudeKeychainCredential(refreshContext, service, refreshed)
		},
	}, nil
}

func loadClaudeCredentialsFile(path string) (claudeCredentialStore, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return claudeCredentialStore{}, err
	}
	if _, err := AccessTokenFromCredentials(data); err != nil {
		return claudeCredentialStore{}, err
	}
	return claudeCredentialStore{
		data: data,
		persist: func(_ context.Context, refreshed []byte) error {
			return writeClaudeCredentialsFile(path, refreshed)
		},
	}, nil
}

func (credentials claudeCredentialStore) accessToken() (string, error) {
	token, err := AccessTokenFromCredentials(credentials.data)
	if err != nil {
		return "", errors.New("Claude credential is malformed")
	}
	return token, nil
}

func (credentials claudeCredentialStore) oauthTokens() (claudeOAuthTokens, bool) {
	var document claudeOAuthDocument
	if err := json.Unmarshal(credentials.data, &document); err != nil || document.ClaudeAIOAuth.RefreshToken == "" {
		return claudeOAuthTokens{}, false
	}
	return document.ClaudeAIOAuth, true
}

func (credentials claudeCredentialStore) canRefresh(now time.Time) bool {
	tokens, ok := credentials.oauthTokens()
	return ok && (tokens.RefreshTokenExpiresAt == 0 || now.UnixMilli() < tokens.RefreshTokenExpiresAt)
}

func (credentials claudeCredentialStore) shouldRefresh(now time.Time) bool {
	tokens, ok := credentials.oauthTokens()
	return ok && tokens.ExpiresAt > 0 && now.Add(claudeRefreshSkew).UnixMilli() >= tokens.ExpiresAt && credentials.canRefresh(now)
}

func (credentials claudeCredentialStore) refresh(ctx context.Context, client *http.Client, options ClaudeOptions, now time.Time) (string, error) {
	tokens, ok := credentials.oauthTokens()
	if !ok || !credentials.canRefresh(now) {
		return "", errors.New("Claude refresh token is unavailable or expired")
	}
	tokenURL := options.OAuthTokenURL
	if tokenURL == "" {
		tokenURL = claudeOAuthTokenURL
	}
	clientID := options.OAuthClientID
	if clientID == "" {
		clientID = claudeOAuthClientID
	}
	scopes := tokens.Scopes
	if len(scopes) == 0 {
		scopes = claudeOAuthDefaultScopes
	}
	payload, err := json.Marshal(struct {
		GrantType    string `json:"grant_type"`
		RefreshToken string `json:"refresh_token"`
		ClientID     string `json:"client_id"`
		Scope        string `json:"scope"`
	}{
		GrantType:    "refresh_token",
		RefreshToken: tokens.RefreshToken,
		ClientID:     clientID,
		Scope:        strings.Join(scopes, " "),
	})
	if err != nil {
		return "", errors.New("encode Claude token refresh")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(string(payload)))
	if err != nil {
		return "", fmt.Errorf("create Claude token refresh: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("Claude token refresh request: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
		return "", fmt.Errorf("Claude token refresh returned HTTP %d", response.StatusCode)
	}
	var refreshed claudeOAuthRefreshResponse
	if err := json.NewDecoder(io.LimitReader(response.Body, 65536)).Decode(&refreshed); err != nil {
		return "", errors.New("Claude token refresh returned invalid data")
	}
	if refreshed.AccessToken == "" {
		return "", errors.New("Claude token refresh returned no access token")
	}
	updated, err := mergeClaudeOAuthRefresh(credentials.data, refreshed, now)
	if err != nil {
		return "", err
	}
	if err := credentials.persist(ctx, updated); err != nil {
		return "", err
	}
	return refreshed.AccessToken, nil
}

func mergeClaudeOAuthRefresh(data []byte, refreshed claudeOAuthRefreshResponse, now time.Time) ([]byte, error) {
	var document map[string]any
	if err := json.Unmarshal(data, &document); err != nil {
		return nil, errors.New("Claude credential is malformed")
	}
	oauth, ok := document["claudeAiOauth"].(map[string]any)
	if !ok {
		return nil, errors.New("Claude credential has no refreshable OAuth session")
	}
	oauth["accessToken"] = refreshed.AccessToken
	if refreshed.RefreshToken != "" {
		oauth["refreshToken"] = refreshed.RefreshToken
	}
	if refreshed.ExpiresIn > 0 {
		oauth["expiresAt"] = now.Add(time.Duration(refreshed.ExpiresIn) * time.Second).UnixMilli()
	}
	if refreshed.RefreshTokenExpiresIn > 0 {
		oauth["refreshTokenExpiresAt"] = now.Add(time.Duration(refreshed.RefreshTokenExpiresIn) * time.Second).UnixMilli()
	}
	if refreshed.Scope != "" {
		oauth["scopes"] = strings.Fields(refreshed.Scope)
	}
	updated, err := json.Marshal(document)
	if err != nil {
		return nil, errors.New("encode refreshed Claude credential")
	}
	return updated, nil
}

func updateClaudeKeychainCredential(ctx context.Context, service string, refreshed []byte) error {
	output, err := exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", service, "-g").CombinedOutput()
	if err != nil {
		return errors.New("Claude Keychain credential is unavailable for refresh")
	}
	match := keychainAccountPattern.FindSubmatch(output)
	if len(match) != 2 || len(match[1]) == 0 {
		return errors.New("Claude Keychain account could not be determined")
	}
	if err := exec.CommandContext(ctx, "/usr/bin/security", "add-generic-password", "-U", "-a", string(match[1]), "-s", service, "-w", string(refreshed)).Run(); err != nil {
		return errors.New("update Claude Keychain credential after refresh")
	}
	return nil
}

func writeClaudeCredentialsFile(path string, refreshed []byte) error {
	directory := filepath.Dir(path)
	temporary, err := os.CreateTemp(directory, ".dualmeter-claude-*")
	if err != nil {
		return fmt.Errorf("create refreshed Claude credential: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		temporary.Close()
		return fmt.Errorf("protect refreshed Claude credential: %w", err)
	}
	if _, err := temporary.Write(refreshed); err != nil {
		temporary.Close()
		return fmt.Errorf("write refreshed Claude credential: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close refreshed Claude credential: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("install refreshed Claude credential: %w", err)
	}
	return nil
}

func AccessTokenFromCredentials(data []byte) (string, error) {
	var value any
	if err := json.Unmarshal(data, &value); err != nil {
		return "", errors.New("credentials are not JSON")
	}
	if token := findAccessToken(value); token != "" {
		return token, nil
	}
	return "", errors.New("access token missing")
}

func findAccessToken(value any) string {
	switch typed := value.(type) {
	case map[string]any:
		if token, ok := typed["accessToken"].(string); ok && token != "" {
			return token
		}
		for _, nested := range typed {
			if token := findAccessToken(nested); token != "" {
				return token
			}
		}
	case []any:
		for _, nested := range typed {
			if token := findAccessToken(nested); token != "" {
				return token
			}
		}
	}
	return ""
}

func homeDir() string {
	if dir, err := os.UserHomeDir(); err == nil {
		return dir
	}
	return ""
}

func min(left, right int) int {
	if left < right {
		return left
	}
	return right
}

func max(left, right int) int {
	if left > right {
		return left
	}
	return right
}

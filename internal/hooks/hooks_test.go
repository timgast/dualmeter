package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dualmeter/internal/config"
	"dualmeter/internal/dashboard"
)

func TestInstallPlanMergesWithoutLeakingToken(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "dualmeter", "config.json")
	writeBridgeConfig(t, configPath, "0.0.0.0:8787", "very-private-token")
	settingsPath := filepath.Join(directory, "settings.json")
	original := []byte(`{
  "theme": "dark",
  "hooks": {
    "Stop": [{"hooks": [{"type": "command", "command": "/usr/local/bin/keep-me"}]}]
  }
}
`)
	if err := os.WriteFile(settingsPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(directory, "dualmeter-bin")
	if err := os.WriteFile(executable, []byte("stand-in executable"), 0o700); err != nil {
		t.Fatal(err)
	}

	plan, err := BuildInstallPlan(InstallOptions{
		Provider: ProviderClaude, ConfigPath: configPath, SettingsPath: settingsPath, Executable: executable,
	})
	if err != nil {
		t.Fatalf("BuildInstallPlan() error = %v", err)
	}
	if plan.EntriesAdded() != 6 {
		t.Fatalf("EntriesAdded() = %d, want 6", plan.EntriesAdded())
	}
	if got, err := os.ReadFile(settingsPath); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("preview changed settings: %q, %v", got, err)
	}
	if _, err := plan.Apply(); err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	entries, err := InstalledEntries(ProviderClaude, settingsPath)
	if err != nil {
		t.Fatalf("InstalledEntries() error = %v", err)
	}
	if entries != 6 {
		t.Fatalf("InstalledEntries() = %d, want 6", entries)
	}
	settings, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(settings), "very-private-token") {
		t.Fatal("provider settings contain the bridge token")
	}
	if !strings.Contains(string(settings), "/usr/local/bin/keep-me") {
		t.Fatal("existing hook was removed")
	}
	helperInfo, err := os.Stat(plan.HelperFile())
	if err != nil {
		t.Fatalf("helper was not installed: %v", err)
	}
	if helperInfo.Mode().Perm() != 0o700 {
		t.Fatalf("helper mode = %o, want 700", helperInfo.Mode().Perm())
	}

	duplicate, err := BuildInstallPlan(InstallOptions{
		Provider: ProviderClaude, ConfigPath: configPath, SettingsPath: settingsPath, Executable: executable,
	})
	if err != nil {
		t.Fatal(err)
	}
	if duplicate.EntriesAdded() != 0 {
		t.Fatalf("duplicate EntriesAdded() = %d, want 0", duplicate.EntriesAdded())
	}
}

func TestRemovePlanKeepsUnrelatedHooks(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "dualmeter", "config.json")
	writeBridgeConfig(t, configPath, "127.0.0.1:8787", "token")
	settingsPath := filepath.Join(directory, "settings.json")
	if err := os.WriteFile(settingsPath, []byte(`{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"/usr/local/bin/keep-me"}]}]}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	executable := filepath.Join(directory, "dualmeter-bin")
	if err := os.WriteFile(executable, []byte("stand-in executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	install, err := BuildInstallPlan(InstallOptions{
		Provider: ProviderCodex, ConfigPath: configPath, SettingsPath: settingsPath, Executable: executable,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := install.Apply(); err != nil {
		t.Fatal(err)
	}
	remove, err := BuildRemovePlan(ProviderCodex, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if remove.EntriesRemoved() != 5 {
		t.Fatalf("EntriesRemoved() = %d, want 5", remove.EntriesRemoved())
	}
	if _, err := remove.Apply(); err != nil {
		t.Fatal(err)
	}
	entries, err := InstalledEntries(ProviderCodex, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if entries != 0 {
		t.Fatalf("InstalledEntries() = %d, want 0", entries)
	}
	settings, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(settings), "/usr/local/bin/keep-me") {
		t.Fatal("unrelated hook was removed")
	}
}

func TestBuildInstallPlanRejectsMalformedSettings(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "config.json")
	writeBridgeConfig(t, configPath, "127.0.0.1:8787", "token")
	settingsPath := filepath.Join(directory, "settings.json")
	original := []byte("{ not valid JSON")
	if err := os.WriteFile(settingsPath, original, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := BuildInstallPlan(InstallOptions{
		Provider: ProviderClaude, ConfigPath: configPath, SettingsPath: settingsPath, Executable: os.Args[0],
	})
	if err == nil {
		t.Fatal("BuildInstallPlan() succeeded with malformed settings")
	}
	if got, err := os.ReadFile(settingsPath); err != nil || !bytes.Equal(got, original) {
		t.Fatalf("malformed settings changed: %q, %v", got, err)
	}
}

func TestEmptyUninstallDoesNotCreateSettings(t *testing.T) {
	settingsPath := filepath.Join(t.TempDir(), "missing", "settings.json")
	plan, err := BuildRemovePlan(ProviderClaude, settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if plan.EntriesRemoved() != 0 {
		t.Fatalf("EntriesRemoved() = %d, want 0", plan.EntriesRemoved())
	}
	if _, err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(settingsPath); !os.IsNotExist(err) {
		t.Fatalf("uninstall created settings file: %v", err)
	}
}

func TestEmitPostsToLocalBridge(t *testing.T) {
	var received struct {
		State      string `json:"state"`
		Detail     string `json:"detail"`
		TTLSeconds int    `json:"ttl_seconds"`
	}
	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.URL.Path != "/api/v1/events/codex" {
			t.Errorf("path = %q", request.URL.Path)
		}
		if request.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("authorization header missing or incorrect")
		}
		if err := json.NewDecoder(request.Body).Decode(&received); err != nil {
			t.Error(err)
		}
		writer.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()

	directory := t.TempDir()
	configPath := filepath.Join(directory, "config.json")
	writeBridgeConfig(t, configPath, strings.TrimPrefix(server.URL, "http://"), "secret")
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := Emit(ctx, configPath, Event{
		Provider: ProviderCodex, State: dashboard.StateWorking, Detail: "tool", TTLSeconds: 90,
	}); err != nil {
		t.Fatalf("Emit() error = %v", err)
	}
	if received.State != "working" || received.Detail != "tool" || received.TTLSeconds != 90 {
		t.Fatalf("received = %+v", received)
	}
}

func TestCodexToolFailedUsesStructuredSignalsOnly(t *testing.T) {
	if !CodexToolFailed(strings.NewReader(`{"tool_response":{"exit_code":1}}`)) {
		t.Fatal("nonzero exit code was not detected")
	}
	if !CodexToolFailed(strings.NewReader(`{"tool_response":{"success":false}}`)) {
		t.Fatal("success=false was not detected")
	}
	if CodexToolFailed(strings.NewReader(`{"tool_response":{"message":"error: expected in normal output"}}`)) {
		t.Fatal("ordinary response text triggered a false failure")
	}
}

func writeBridgeConfig(t *testing.T, path, listen, token string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := config.Config{Listen: listen, AccessToken: token, RefreshSeconds: 60}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

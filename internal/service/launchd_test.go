package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dualmeter/internal/config"
)

func TestBuildLaunchdPlanDoesNotExposeToken(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "config", "config.json")
	writeConfig(t, configPath, "very-private-token")
	executable := filepath.Join(directory, "dualmeter")
	if err := os.WriteFile(executable, []byte("bridge executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	plan, err := BuildLaunchdPlan(LaunchdOptions{
		ConfigPath: configPath, Executable: executable, SupportDir: filepath.Dir(configPath),
		LaunchAgentsDir: filepath.Join(directory, "LaunchAgents"), UserID: 501,
	})
	if err != nil {
		t.Fatal(err)
	}
	plist := string(plan.PlistData())
	if strings.Contains(plist, "very-private-token") {
		t.Fatal("token was written into launchd plist")
	}
	if !strings.Contains(plist, LaunchdLabel) || !strings.Contains(plist, configPath) {
		t.Fatalf("plist missing service details: %s", plist)
	}
	if !strings.Contains(plist, "<key>KeepAlive</key><true/>") {
		t.Fatalf("plist does not restart after a clean bridge exit: %s", plist)
	}
}

func TestApplyWritesPrivateBridgeAndPlist(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "config", "config.json")
	writeConfig(t, configPath, "token")
	executable := filepath.Join(directory, "dualmeter")
	if err := os.WriteFile(executable, []byte("bridge executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	plan, err := BuildLaunchdPlan(LaunchdOptions{
		ConfigPath: configPath, Executable: executable, SupportDir: filepath.Dir(configPath),
		LaunchAgentsDir: filepath.Join(directory, "LaunchAgents"), UserID: 501,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Stat(plan.BinaryPath)
	if err != nil {
		t.Fatal(err)
	}
	if binary.Mode().Perm() != 0o700 {
		t.Fatalf("bridge binary mode = %o, want 700", binary.Mode().Perm())
	}
	plist, err := os.Stat(plan.PlistPath)
	if err != nil {
		t.Fatal(err)
	}
	if plist.Mode().Perm() != 0o600 {
		t.Fatalf("plist mode = %o, want 600", plist.Mode().Perm())
	}
}

func TestHealthURLUsesLoopbackForLANListener(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "config.json")
	writeConfig(t, configPath, "token")
	plan, err := BuildLaunchdPlan(LaunchdOptions{
		ConfigPath: configPath, Executable: os.Args[0], SupportDir: directory,
		LaunchAgentsDir: filepath.Join(directory, "LaunchAgents"), UserID: 501,
	})
	if err != nil {
		t.Fatal(err)
	}
	endpoint, err := plan.HealthURL()
	if err != nil {
		t.Fatal(err)
	}
	if endpoint != "http://127.0.0.1:8787/healthz" {
		t.Fatalf("HealthURL() = %q", endpoint)
	}
}

func writeConfig(t *testing.T, path, token string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(config.Config{Listen: "0.0.0.0:8787", AccessToken: token, RefreshSeconds: 60})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

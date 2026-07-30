// Package service installs a small, user-level macOS launchd wrapper around
// the DualMeter bridge. It keeps the bridge independent from a terminal or
// editor session and never writes the display token into launchd settings.
package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"dualmeter/internal/config"
)

const LaunchdLabel = "local.dualmeter.bridge"

type LaunchdOptions struct {
	ConfigPath      string
	Executable      string
	SupportDir      string
	LaunchAgentsDir string
	UserID          int
}

// LaunchdPlan describes the exact files and commands an opt-in installation
// will use. BuildLaunchdPlan is side-effect free.
type LaunchdPlan struct {
	options    LaunchdOptions
	BinaryPath string
	PlistPath  string
	StdoutPath string
	StderrPath string
	plist      []byte
}

func DefaultLaunchdOptions(configPath, executable string) (LaunchdOptions, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return LaunchdOptions{}, fmt.Errorf("find home directory: %w", err)
	}
	return LaunchdOptions{
		ConfigPath:      configPath,
		Executable:      executable,
		SupportDir:      filepath.Dir(configPath),
		LaunchAgentsDir: filepath.Join(home, "Library", "LaunchAgents"),
		UserID:          os.Getuid(),
	}, nil
}

func BuildLaunchdPlan(options LaunchdOptions) (LaunchdPlan, error) {
	if options.ConfigPath == "" {
		return LaunchdPlan{}, errors.New("bridge config path is required")
	}
	if options.Executable == "" {
		return LaunchdPlan{}, errors.New("current DualMeter executable is required")
	}
	if options.SupportDir == "" || options.LaunchAgentsDir == "" || options.UserID < 0 {
		return LaunchdPlan{}, errors.New("launchd installation paths are required")
	}
	cfg, err := config.Load(options.ConfigPath)
	if err != nil {
		return LaunchdPlan{}, fmt.Errorf("read bridge config: %w", err)
	}
	if cfg.AccessToken == "" {
		return LaunchdPlan{}, errors.New("bridge config has no access token")
	}
	plan := LaunchdPlan{
		options:    options,
		BinaryPath: filepath.Join(options.SupportDir, "bin", "dualmeter-bridge"),
		PlistPath:  filepath.Join(options.LaunchAgentsDir, LaunchdLabel+".plist"),
		StdoutPath: filepath.Join(options.SupportDir, "logs", "bridge.out.log"),
		StderrPath: filepath.Join(options.SupportDir, "logs", "bridge.err.log"),
	}
	plan.plist = launchdPlist(plan)
	return plan, nil
}

func launchdPlist(plan LaunchdPlan) []byte {
	stringValue := func(value string) string {
		var escaped bytes.Buffer
		_ = xml.EscapeText(&escaped, []byte(value))
		return "<string>" + escaped.String() + "</string>"
	}
	return []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n" +
		"<!DOCTYPE plist PUBLIC \"-//Apple//DTD PLIST 1.0//EN\" \"http://www.apple.com/DTDs/PropertyList-1.0.dtd\">\n" +
		"<plist version=\"1.0\">\n<dict>\n" +
		"  <key>Label</key>" + stringValue(LaunchdLabel) + "\n" +
		"  <key>ProgramArguments</key>\n  <array>\n    " + stringValue(plan.BinaryPath) + "\n    " +
		stringValue("--config") + "\n    " + stringValue(plan.options.ConfigPath) + "\n  </array>\n" +
		"  <key>RunAtLoad</key><true/>\n" +
		// KeepAlive must cover an orderly process exit too: the bridge handles
		// SIGTERM cleanly, and a successful exit after a wake must not leave
		// the display permanently offline. "bootout" explicitly unloads the
		// job during updates, so it remains the deliberate stop mechanism.
		"  <key>KeepAlive</key><true/>\n" +
		"  <key>ThrottleInterval</key><integer>10</integer>\n" +
		"  <key>ProcessType</key>" + stringValue("Background") + "\n" +
		"  <key>StandardOutPath</key>" + stringValue(plan.StdoutPath) + "\n" +
		"  <key>StandardErrorPath</key>" + stringValue(plan.StderrPath) + "\n" +
		"</dict>\n</plist>\n")
}

func (plan LaunchdPlan) PlistData() []byte { return append([]byte(nil), plan.plist...) }

// Apply writes the private bridge executable and launchd configuration. Call
// Start separately only after this succeeds.
func (plan LaunchdPlan) Apply() error {
	if err := copyExecutable(plan.options.Executable, plan.BinaryPath); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plan.StdoutPath), 0o700); err != nil {
		return fmt.Errorf("create bridge log directory: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(plan.PlistPath), 0o700); err != nil {
		return fmt.Errorf("create LaunchAgents directory: %w", err)
	}
	if err := writeAtomic(plan.PlistPath, plan.plist, 0o600); err != nil {
		return err
	}
	return nil
}

// Start asks launchd to reload this exact user service and start it now.
func (plan LaunchdPlan) Start(ctx context.Context) error {
	if runtime.GOOS != "darwin" {
		return errors.New("launchd bridge service is supported only on macOS")
	}
	domain := fmt.Sprintf("gui/%d", plan.options.UserID)
	// bootout is deliberately best-effort: first installs have nothing to stop.
	_ = exec.CommandContext(ctx, "launchctl", "bootout", domain, plan.PlistPath).Run()
	if output, err := exec.CommandContext(ctx, "launchctl", "bootstrap", domain, plan.PlistPath).CombinedOutput(); err != nil {
		return fmt.Errorf("bootstrap DualMeter service: %w: %s", err, strings.TrimSpace(string(output)))
	}
	target := domain + "/" + LaunchdLabel
	if output, err := exec.CommandContext(ctx, "launchctl", "kickstart", "-k", target).CombinedOutput(); err != nil {
		return fmt.Errorf("start DualMeter service: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// Uninstall stops this exact managed job and removes only the files that
// DualMeter created. The private configuration and logs intentionally remain.
func (plan LaunchdPlan) Uninstall(ctx context.Context) error {
	if runtime.GOOS != "darwin" {
		return errors.New("launchd bridge service is supported only on macOS")
	}
	domain := fmt.Sprintf("gui/%d", plan.options.UserID)
	// This is intentionally idempotent: a crashed or already-unloaded bridge
	// must not prevent its private executable and plist from being removed.
	_ = exec.CommandContext(ctx, "launchctl", "bootout", domain, plan.PlistPath).Run()
	return plan.RemoveFiles()
}

func (plan LaunchdPlan) ServiceTarget() string {
	return fmt.Sprintf("gui/%d/%s", plan.options.UserID, LaunchdLabel)
}

// HealthURL converts the bridge listener to a loopback probe. The display
// still uses its configured LAN address, but local launchd validation should
// not depend on Wi-Fi or mDNS after a wake.
func (plan LaunchdPlan) HealthURL() (string, error) {
	cfg, err := config.Load(plan.options.ConfigPath)
	if err != nil {
		return "", err
	}
	host, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return "", fmt.Errorf("parse bridge listen address %q: %w", cfg.Listen, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port) + "/healthz", nil
}

// WaitForHealthy gives launchd a bounded startup window. It does not log
// provider data or credentials.
func (plan LaunchdPlan) WaitForHealthy(ctx context.Context) error {
	endpoint, err := plan.HealthURL()
	if err != nil {
		return err
	}
	client := http.Client{Timeout: time.Second}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err == nil {
			response, requestErr := client.Do(request)
			if requestErr == nil {
				response.Body.Close()
				if response.StatusCode == http.StatusOK {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for bridge health: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

// RemoveFiles is separated from service-manager shutdown so tests and a
// future recovery tool can verify that uninstall never removes configuration.
func (plan LaunchdPlan) RemoveFiles() error {
	if err := removeManagedFile(plan.PlistPath, "LaunchAgent plist"); err != nil {
		return err
	}
	return removeManagedFile(plan.BinaryPath, "bridge binary")
}

func copyExecutable(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open DualMeter executable: %w", err)
	}
	defer input.Close()
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return fmt.Errorf("create bridge binary directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(destination), ".dualmeter-bridge-*")
	if err != nil {
		return fmt.Errorf("create bridge binary: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := io.Copy(temporary, input); err != nil {
		temporary.Close()
		return fmt.Errorf("copy bridge binary: %w", err)
	}
	if err := temporary.Chmod(0o700); err != nil {
		temporary.Close()
		return fmt.Errorf("set bridge binary permissions: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close bridge binary: %w", err)
	}
	if err := os.Rename(temporaryPath, destination); err != nil {
		return fmt.Errorf("install bridge binary: %w", err)
	}
	return nil
}

func writeAtomic(path string, data []byte, mode os.FileMode) error {
	temporary, err := os.OpenFile(filepath.Join(filepath.Dir(path), ".dualmeter-launchd.tmp"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create temporary launchd plist: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write launchd plist: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close launchd plist: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("install launchd plist: %w", err)
	}
	return nil
}

func removeManagedFile(path, label string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove managed %s: %w", label, err)
	}
	return nil
}

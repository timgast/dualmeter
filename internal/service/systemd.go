package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dualmeter/internal/config"
)

const SystemdUnitName = "dualmeter-bridge.service"

type SystemdOptions struct {
	ConfigPath string
	Executable string
	SupportDir string
	UnitDir    string
}

// SystemdPlan describes a user-level service. It deliberately has no token:
// the bridge reads its private configuration at runtime.
type SystemdPlan struct {
	options    SystemdOptions
	BinaryPath string
	UnitPath   string
	unit       []byte
}

func DefaultSystemdOptions(configPath, executable string) (SystemdOptions, error) {
	configDir, err := os.UserConfigDir()
	if err != nil {
		return SystemdOptions{}, fmt.Errorf("find user config directory: %w", err)
	}
	return SystemdOptions{
		ConfigPath: configPath,
		Executable: executable,
		SupportDir: filepath.Dir(configPath),
		UnitDir:    filepath.Join(configDir, "systemd", "user"),
	}, nil
}

func BuildSystemdPlan(options SystemdOptions) (SystemdPlan, error) {
	if options.ConfigPath == "" || options.Executable == "" || options.SupportDir == "" || options.UnitDir == "" {
		return SystemdPlan{}, errors.New("systemd service installation paths are required")
	}
	cfg, err := config.Load(options.ConfigPath)
	if err != nil {
		return SystemdPlan{}, fmt.Errorf("read bridge config: %w", err)
	}
	if cfg.AccessToken == "" {
		return SystemdPlan{}, errors.New("bridge config has no access token")
	}
	plan := SystemdPlan{
		options:    options,
		BinaryPath: filepath.Join(options.SupportDir, "bin", "dualmeter-bridge"),
		UnitPath:   filepath.Join(options.UnitDir, SystemdUnitName),
	}
	plan.unit = systemdUnit(plan)
	return plan, nil
}

func systemdQuote(value string) string {
	return `"` + strings.NewReplacer("\\", "\\\\", `"`, `\\"`).Replace(value) + `"`
}

func systemdUnit(plan SystemdPlan) []byte {
	return []byte("[Unit]\n" +
		"Description=DualMeter local usage bridge\n" +
		"Wants=network-online.target\n" +
		"After=network-online.target\n\n" +
		"[Service]\n" +
		"Type=simple\n" +
		"ExecStart=" + systemdQuote(plan.BinaryPath) + " --config " + systemdQuote(plan.options.ConfigPath) + "\n" +
		"Restart=always\n" +
		"RestartSec=5\n" +
		"NoNewPrivileges=true\n\n" +
		"[Install]\n" +
		"WantedBy=default.target\n")
}

func (plan SystemdPlan) UnitData() []byte { return append([]byte(nil), plan.unit...) }

func (plan SystemdPlan) Apply() error {
	if err := copyExecutable(plan.options.Executable, plan.BinaryPath); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(plan.UnitPath), 0o700); err != nil {
		return fmt.Errorf("create systemd user unit directory: %w", err)
	}
	if err := writeAtomic(plan.UnitPath, plan.unit, 0o600); err != nil {
		return err
	}
	return nil
}

func (plan SystemdPlan) Start(ctx context.Context) error {
	for _, arguments := range [][]string{
		{"--user", "daemon-reload"},
		{"--user", "enable", SystemdUnitName},
		{"--user", "restart", SystemdUnitName},
	} {
		if output, err := exec.CommandContext(ctx, "systemctl", arguments...).CombinedOutput(); err != nil {
			return fmt.Errorf("systemctl %s: %w: %s", strings.Join(arguments, " "), err, strings.TrimSpace(string(output)))
		}
	}
	return nil
}

func (plan SystemdPlan) HealthURL() (string, error) {
	return LocalHealthURL(plan.options.ConfigPath)
}

func (plan SystemdPlan) IsActive(ctx context.Context) error {
	if output, err := exec.CommandContext(ctx, "systemctl", "--user", "is-active", "--quiet", SystemdUnitName).CombinedOutput(); err != nil {
		return fmt.Errorf("DualMeter systemd user service is not active: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// Uninstall removes this user's systemd unit and managed executable while
// retaining the private bridge configuration and logs for a later reinstall.
func (plan SystemdPlan) Uninstall(ctx context.Context) error {
	if _, err := os.Stat(plan.UnitPath); err == nil {
		if output, err := exec.CommandContext(ctx, "systemctl", "--user", "disable", "--now", SystemdUnitName).CombinedOutput(); err != nil {
			return fmt.Errorf("stop systemd user service: %w: %s", err, strings.TrimSpace(string(output)))
		}
		if err := removeManagedFile(plan.UnitPath, "systemd unit"); err != nil {
			return err
		}
		if output, err := exec.CommandContext(ctx, "systemctl", "--user", "daemon-reload").CombinedOutput(); err != nil {
			return fmt.Errorf("reload systemd user units: %w: %s", err, strings.TrimSpace(string(output)))
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect systemd unit: %w", err)
	}
	return removeManagedFile(plan.BinaryPath, "bridge binary")
}

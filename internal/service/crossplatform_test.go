package service

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildSystemdPlanDoesNotExposeToken(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "config", "config.json")
	writeConfig(t, configPath, "very-private-token")
	executable := filepath.Join(directory, "dualmeter")
	if err := os.WriteFile(executable, []byte("bridge executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	plan, err := BuildSystemdPlan(SystemdOptions{
		ConfigPath: configPath,
		Executable: executable,
		SupportDir: filepath.Dir(configPath),
		UnitDir:    filepath.Join(directory, "systemd", "user"),
	})
	if err != nil {
		t.Fatal(err)
	}
	unit := string(plan.UnitData())
	if strings.Contains(unit, "very-private-token") {
		t.Fatal("token was written into systemd unit")
	}
	if !strings.Contains(unit, "Restart=always") || !strings.Contains(unit, "NoNewPrivileges=true") {
		t.Fatalf("systemd unit missing hardening: %s", unit)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(plan.UnitPath); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("unit mode = %o, want 600", info.Mode().Perm())
	}
}

func TestBuildWindowsTaskPlanDoesNotExposeToken(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "config", "config.json")
	writeConfig(t, configPath, "very-private-token")
	executable := filepath.Join(directory, "dualmeter.exe")
	if err := os.WriteFile(executable, []byte("bridge executable"), 0o700); err != nil {
		t.Fatal(err)
	}
	plan, err := BuildWindowsTaskPlan(WindowsTaskOptions{
		ConfigPath: configPath,
		Executable: executable,
		SupportDir: filepath.Dir(configPath),
	})
	if err != nil {
		t.Fatal(err)
	}
	task := string(plan.TaskData())
	if strings.Contains(task, "very-private-token") {
		t.Fatal("token was written into task XML")
	}
	if !strings.Contains(task, "InteractiveToken") || !strings.Contains(task, "RestartOnFailure") {
		t.Fatalf("task is missing per-user recovery configuration: %s", task)
	}
	if err := plan.Apply(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(plan.TaskPath); err != nil {
		t.Fatal(err)
	} else if info.Mode().Perm() != 0o600 {
		t.Fatalf("task mode = %o, want 600", info.Mode().Perm())
	}
}

func TestWindowsArgumentQuotesSpacesAndTrailingSlash(t *testing.T) {
	if got, want := windowsArgument(`C:\Users\A Person\DualMeter\`), `"C:\Users\A Person\DualMeter\\"`; got != want {
		t.Fatalf("windowsArgument() = %q, want %q", got, want)
	}
}

func TestRemoveManagedFilesPreservesPrivateConfig(t *testing.T) {
	directory := t.TempDir()
	configPath := filepath.Join(directory, "config", "config.json")
	writeConfig(t, configPath, "very-private-token")
	executable := filepath.Join(directory, "dualmeter")
	if err := os.WriteFile(executable, []byte("bridge executable"), 0o700); err != nil {
		t.Fatal(err)
	}

	systemd, err := BuildSystemdPlan(SystemdOptions{
		ConfigPath: configPath, Executable: executable, SupportDir: filepath.Dir(configPath), UnitDir: filepath.Join(directory, "systemd", "user"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := systemd.Apply(); err != nil {
		t.Fatal(err)
	}
	if err := removeManagedFile(systemd.UnitPath, "systemd unit"); err != nil {
		t.Fatal(err)
	}
	if err := removeManagedFile(systemd.BinaryPath, "bridge binary"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(configPath); err != nil {
		t.Fatalf("private config was removed: %v", err)
	}
	if _, err := os.Stat(systemd.UnitPath); !os.IsNotExist(err) {
		t.Fatalf("systemd unit still exists: %v", err)
	}
	if _, err := os.Stat(systemd.BinaryPath); !os.IsNotExist(err) {
		t.Fatalf("managed binary still exists: %v", err)
	}
}

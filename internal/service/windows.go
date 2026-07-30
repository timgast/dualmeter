package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"dualmeter/internal/config"
)

const WindowsTaskName = "DualMeter Bridge"

type WindowsTaskOptions struct {
	ConfigPath string
	Executable string
	SupportDir string
}

// WindowsTaskPlan uses a per-user scheduled task. It needs neither elevation
// nor a Windows service account, and keeps the display token out of task XML.
type WindowsTaskPlan struct {
	options    WindowsTaskOptions
	BinaryPath string
	TaskPath   string
	task       []byte
}

func DefaultWindowsTaskOptions(configPath, executable string) (WindowsTaskOptions, error) {
	if configPath == "" || executable == "" {
		return WindowsTaskOptions{}, errors.New("bridge config path and executable are required")
	}
	return WindowsTaskOptions{
		ConfigPath: configPath,
		Executable: executable,
		SupportDir: filepath.Dir(configPath),
	}, nil
}

func BuildWindowsTaskPlan(options WindowsTaskOptions) (WindowsTaskPlan, error) {
	if options.ConfigPath == "" || options.Executable == "" || options.SupportDir == "" {
		return WindowsTaskPlan{}, errors.New("Windows task installation paths are required")
	}
	cfg, err := config.Load(options.ConfigPath)
	if err != nil {
		return WindowsTaskPlan{}, fmt.Errorf("read bridge config: %w", err)
	}
	if cfg.AccessToken == "" {
		return WindowsTaskPlan{}, errors.New("bridge config has no access token")
	}
	plan := WindowsTaskPlan{
		options:    options,
		BinaryPath: filepath.Join(options.SupportDir, "bin", "dualmeter-bridge.exe"),
		TaskPath:   filepath.Join(options.SupportDir, "dualmeter-bridge-task.xml"),
	}
	plan.task = windowsTaskXML(plan)
	return plan, nil
}

func xmlValue(value string) string {
	var escaped bytes.Buffer
	_ = xml.EscapeText(&escaped, []byte(value))
	return escaped.String()
}

func windowsArgument(value string) string {
	var result strings.Builder
	result.WriteByte('"')
	backslashes := 0
	for _, character := range value {
		switch character {
		case '\\':
			backslashes++
		case '"':
			result.WriteString(strings.Repeat("\\", backslashes*2+1))
			result.WriteRune(character)
			backslashes = 0
		default:
			result.WriteString(strings.Repeat("\\", backslashes))
			result.WriteRune(character)
			backslashes = 0
		}
	}
	result.WriteString(strings.Repeat("\\", backslashes*2))
	result.WriteByte('"')
	return result.String()
}

func windowsTaskXML(plan WindowsTaskPlan) []byte {
	return []byte("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\r\n" +
		"<Task version=\"1.4\" xmlns=\"http://schemas.microsoft.com/windows/2004/02/mit/task\">\r\n" +
		"  <RegistrationInfo><Description>DualMeter local usage bridge</Description></RegistrationInfo>\r\n" +
		"  <Triggers><LogonTrigger><Enabled>true</Enabled></LogonTrigger></Triggers>\r\n" +
		"  <Principals><Principal id=\"Author\"><LogonType>InteractiveToken</LogonType><RunLevel>LeastPrivilege</RunLevel></Principal></Principals>\r\n" +
		"  <Settings><MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy><DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries><StopIfGoingOnBatteries>false</StopIfGoingOnBatteries><AllowHardTerminate>true</AllowHardTerminate><StartWhenAvailable>true</StartWhenAvailable><RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable><AllowStartOnDemand>true</AllowStartOnDemand><Enabled>true</Enabled><Hidden>false</Hidden><RunOnlyIfIdle>false</RunOnlyIfIdle><WakeToRun>false</WakeToRun><ExecutionTimeLimit>PT0S</ExecutionTimeLimit><Priority>7</Priority><RestartOnFailure><Interval>PT1M</Interval><Count>3</Count></RestartOnFailure></Settings>\r\n" +
		"  <Actions Context=\"Author\"><Exec><Command>" + xmlValue(plan.BinaryPath) + "</Command><Arguments>--config " + xmlValue(windowsArgument(plan.options.ConfigPath)) + "</Arguments></Exec></Actions>\r\n" +
		"</Task>\r\n")
}

func (plan WindowsTaskPlan) TaskData() []byte { return append([]byte(nil), plan.task...) }

func (plan WindowsTaskPlan) Stop(ctx context.Context) {
	_ = exec.CommandContext(ctx, "schtasks", "/End", "/TN", WindowsTaskName).Run()
}

func (plan WindowsTaskPlan) Apply() error {
	if err := copyExecutable(plan.options.Executable, plan.BinaryPath); err != nil {
		return err
	}
	if err := writeAtomic(plan.TaskPath, plan.task, 0o600); err != nil {
		return err
	}
	return nil
}

func (plan WindowsTaskPlan) Start(ctx context.Context) error {
	if output, err := exec.CommandContext(ctx, "schtasks", "/Create", "/TN", WindowsTaskName, "/XML", plan.TaskPath, "/F").CombinedOutput(); err != nil {
		return fmt.Errorf("create DualMeter scheduled task: %w: %s", err, strings.TrimSpace(string(output)))
	}
	if output, err := exec.CommandContext(ctx, "schtasks", "/Run", "/TN", WindowsTaskName).CombinedOutput(); err != nil {
		return fmt.Errorf("start DualMeter scheduled task: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func (plan WindowsTaskPlan) HealthURL() (string, error) {
	return LocalHealthURL(plan.options.ConfigPath)
}

func (plan WindowsTaskPlan) IsActive(ctx context.Context) error {
	if output, err := exec.CommandContext(ctx, "schtasks", "/Query", "/TN", WindowsTaskName).CombinedOutput(); err != nil {
		return fmt.Errorf("DualMeter scheduled task is not registered: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

// Uninstall removes the per-user scheduled task and managed executable while
// retaining the private bridge configuration and logs for a later reinstall.
func (plan WindowsTaskPlan) Uninstall(ctx context.Context) error {
	if _, err := os.Stat(plan.TaskPath); err == nil {
		if err := exec.CommandContext(ctx, "schtasks", "/Query", "/TN", WindowsTaskName).Run(); err == nil {
			if output, err := exec.CommandContext(ctx, "schtasks", "/Delete", "/TN", WindowsTaskName, "/F").CombinedOutput(); err != nil {
				return fmt.Errorf("delete DualMeter scheduled task: %w: %s", err, strings.TrimSpace(string(output)))
			}
		}
		if err := removeManagedFile(plan.TaskPath, "scheduled task definition"); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect scheduled task definition: %w", err)
	}
	return removeManagedFile(plan.BinaryPath, "bridge binary")
}

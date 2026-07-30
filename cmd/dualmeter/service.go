package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"time"

	"dualmeter/internal/config"
	"dualmeter/internal/service"
)

func runServiceCommand(arguments []string) error {
	if len(arguments) == 0 {
		return errors.New("usage: dualmeter service <install|status|uninstall> [options]")
	}
	switch arguments[0] {
	case "install":
		return runServiceInstall(arguments[1:])
	case "status":
		return runServiceStatus(arguments[1:])
	case "uninstall":
		return runServiceUninstall(arguments[1:])
	default:
		return errors.New("usage: dualmeter service <install|status|uninstall> [options]")
	}
}

func macOSServicePlan(configPath string) (service.LaunchdPlan, error) {
	executable, err := os.Executable()
	if err != nil {
		return service.LaunchdPlan{}, fmt.Errorf("find current executable: %w", err)
	}
	options, err := service.DefaultLaunchdOptions(configPath, executable)
	if err != nil {
		return service.LaunchdPlan{}, err
	}
	return service.BuildLaunchdPlan(options)
}

func runServiceInstall(arguments []string) error {
	flags := flag.NewFlagSet("service install", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", config.DefaultPath(), "bridge config path")
	apply := flags.Bool("apply", false, "install and start the macOS LaunchAgent")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		return installMacOSService(*configPath, *apply)
	case "linux":
		return installSystemdService(*configPath, *apply)
	case "windows":
		return installWindowsTask(*configPath, *apply)
	default:
		return fmt.Errorf("managed bridge service is not supported on %s", runtime.GOOS)
	}
}

func runServiceStatus(arguments []string) error {
	flags := flag.NewFlagSet("service status", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", config.DefaultPath(), "bridge config path")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	switch runtime.GOOS {
	case "darwin":
		return statusMacOSService(*configPath)
	case "linux":
		return statusSystemdService(*configPath)
	case "windows":
		return statusWindowsTask(*configPath)
	default:
		return fmt.Errorf("managed bridge service is not supported on %s", runtime.GOOS)
	}
}

func runServiceUninstall(arguments []string) error {
	flags := flag.NewFlagSet("service uninstall", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", config.DefaultPath(), "bridge config path")
	apply := flags.Bool("apply", false, "stop and remove the managed bridge service")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	if !*apply {
		fmt.Println("Preview only. Re-run with --apply to stop the managed bridge and remove its managed files.")
		fmt.Println("The private configuration, provider credentials, and bridge logs are preserved.")
		return nil
	}
	switch runtime.GOOS {
	case "darwin":
		return uninstallMacOSService(*configPath)
	case "linux":
		return uninstallSystemdService(*configPath)
	case "windows":
		return uninstallWindowsTask(*configPath)
	default:
		return fmt.Errorf("managed bridge service is not supported on %s", runtime.GOOS)
	}
}

func installMacOSService(configPath string, apply bool) error {
	plan, err := macOSServicePlan(configPath)
	if err != nil {
		return err
	}
	fmt.Printf("Bridge binary: %s\n", plan.BinaryPath)
	fmt.Printf("LaunchAgent: %s\n", plan.PlistPath)
	fmt.Printf("Logs: %s and %s\n", plan.StdoutPath, plan.StderrPath)
	fmt.Println("The LaunchAgent receives only the private config path; it never contains the display token.")
	if !apply {
		fmt.Println("Preview only. Re-run with --apply to install, start, and verify the managed bridge.")
		return nil
	}
	if err := plan.Apply(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := plan.Start(ctx); err != nil {
		return err
	}
	if err := plan.WaitForHealthy(ctx); err != nil {
		return err
	}
	fmt.Printf("DualMeter bridge is managed by launchd (%s) and healthy.\n", plan.ServiceTarget())
	return nil
}

func statusMacOSService(configPath string) error {
	plan, err := macOSServicePlan(configPath)
	if err != nil {
		return err
	}
	if output, err := exec.Command("launchctl", "print", plan.ServiceTarget()).CombinedOutput(); err != nil {
		return fmt.Errorf("DualMeter LaunchAgent is not loaded (%s): %w", plan.ServiceTarget(), err)
	} else if len(output) == 0 {
		return fmt.Errorf("DualMeter LaunchAgent returned no status (%s)", plan.ServiceTarget())
	}
	endpoint, err := plan.HealthURL()
	if err != nil {
		return err
	}
	if err := requireHealthy(endpoint); err != nil {
		return err
	}
	fmt.Printf("DualMeter LaunchAgent is loaded and healthy at %s\n", endpoint)
	return nil
}

func uninstallMacOSService(configPath string) error {
	plan, err := macOSServicePlan(configPath)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := plan.Uninstall(ctx); err != nil {
		return err
	}
	fmt.Printf("Removed the managed DualMeter bridge. Preserved private configuration at %s.\n", configPath)
	return nil
}

func installSystemdService(configPath string, apply bool) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find current executable: %w", err)
	}
	options, err := service.DefaultSystemdOptions(configPath, executable)
	if err != nil {
		return err
	}
	plan, err := service.BuildSystemdPlan(options)
	if err != nil {
		return err
	}
	fmt.Printf("Bridge binary: %s\n", plan.BinaryPath)
	fmt.Printf("systemd user unit: %s\n", plan.UnitPath)
	fmt.Println("The unit receives only the private config path; it never contains the display token.")
	if !apply {
		fmt.Println("Preview only. Re-run with --apply to install, start, and verify the managed bridge.")
		return nil
	}
	if err := plan.Apply(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := plan.Start(ctx); err != nil {
		return err
	}
	endpoint, err := plan.HealthURL()
	if err != nil {
		return err
	}
	if err := waitForHealthy(ctx, endpoint); err != nil {
		return err
	}
	fmt.Printf("DualMeter bridge is managed by systemd --user and healthy at %s.\n", endpoint)
	return nil
}

func statusSystemdService(configPath string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find current executable: %w", err)
	}
	options, err := service.DefaultSystemdOptions(configPath, executable)
	if err != nil {
		return err
	}
	plan, err := service.BuildSystemdPlan(options)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := plan.IsActive(ctx); err != nil {
		return err
	}
	endpoint, err := plan.HealthURL()
	if err != nil {
		return err
	}
	if err := requireHealthy(endpoint); err != nil {
		return err
	}
	fmt.Printf("DualMeter systemd user service is active and healthy at %s\n", endpoint)
	return nil
}

func uninstallSystemdService(configPath string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find current executable: %w", err)
	}
	options, err := service.DefaultSystemdOptions(configPath, executable)
	if err != nil {
		return err
	}
	plan, err := service.BuildSystemdPlan(options)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := plan.Uninstall(ctx); err != nil {
		return err
	}
	fmt.Printf("Removed the managed DualMeter bridge. Preserved private configuration at %s.\n", configPath)
	return nil
}

func installWindowsTask(configPath string, apply bool) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find current executable: %w", err)
	}
	options, err := service.DefaultWindowsTaskOptions(configPath, executable)
	if err != nil {
		return err
	}
	plan, err := service.BuildWindowsTaskPlan(options)
	if err != nil {
		return err
	}
	fmt.Printf("Bridge binary: %s\n", plan.BinaryPath)
	fmt.Printf("Scheduled task definition: %s\n", plan.TaskPath)
	fmt.Println("The task receives only the private config path; it never contains the display token.")
	if !apply {
		fmt.Println("Preview only. Re-run with --apply to install, start, and verify the managed bridge.")
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	plan.Stop(ctx)
	if err := plan.Apply(); err != nil {
		return err
	}
	if err := plan.Start(ctx); err != nil {
		return err
	}
	endpoint, err := plan.HealthURL()
	if err != nil {
		return err
	}
	if err := waitForHealthy(ctx, endpoint); err != nil {
		return err
	}
	fmt.Printf("DualMeter bridge is managed by Task Scheduler and healthy at %s.\n", endpoint)
	return nil
}

func statusWindowsTask(configPath string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find current executable: %w", err)
	}
	options, err := service.DefaultWindowsTaskOptions(configPath, executable)
	if err != nil {
		return err
	}
	plan, err := service.BuildWindowsTaskPlan(options)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := plan.IsActive(ctx); err != nil {
		return err
	}
	endpoint, err := plan.HealthURL()
	if err != nil {
		return err
	}
	if err := requireHealthy(endpoint); err != nil {
		return err
	}
	fmt.Printf("DualMeter scheduled task is registered and healthy at %s\n", endpoint)
	return nil
}

func uninstallWindowsTask(configPath string) error {
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find current executable: %w", err)
	}
	options, err := service.DefaultWindowsTaskOptions(configPath, executable)
	if err != nil {
		return err
	}
	plan, err := service.BuildWindowsTaskPlan(options)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	if err := plan.Uninstall(ctx); err != nil {
		return err
	}
	fmt.Printf("Removed the managed DualMeter bridge. Preserved private configuration at %s.\n", configPath)
	return nil
}

func requireHealthy(endpoint string) error {
	response, err := (&http.Client{Timeout: 2 * time.Second}).Get(endpoint)
	if err != nil {
		return fmt.Errorf("DualMeter service is registered but bridge health check failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("DualMeter bridge health check returned %s", response.Status)
	}
	return nil
}

func waitForHealthy(ctx context.Context, endpoint string) error {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		if err := requireHealthy(endpoint); err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for bridge health: %w", ctx.Err())
		case <-ticker.C:
		}
	}
}

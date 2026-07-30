package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"dualmeter/internal/config"
	"dualmeter/internal/dashboard"
	"dualmeter/internal/hooks"
)

func runHookCommand(kind string, arguments []string) error {
	if len(arguments) == 0 {
		return hookUsage(kind)
	}
	switch arguments[0] {
	case "install":
		return runHookInstall(arguments[1:])
	case "uninstall":
		return runHookUninstall(arguments[1:])
	case "status":
		return runHookStatus(arguments[1:])
	case "emit":
		if kind != "hook" {
			return errors.New("emit is reserved for the installed local helper")
		}
		return runHookEmit(arguments[1:])
	default:
		return hookUsage(kind)
	}
}

func hookUsage(kind string) error {
	if kind == "hook" {
		return errors.New("usage: dualmeter hook emit [options]")
	}
	return errors.New("usage: dualmeter hooks <install|status|uninstall> [options]")
}

func runHookInstall(arguments []string) error {
	if len(arguments) == 0 {
		return errors.New("usage: dualmeter hooks install <claude|codex> [--config PATH] [--apply]")
	}
	provider, err := hooks.ParseProvider(arguments[0])
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("hooks install", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", config.DefaultPath(), "bridge config path")
	apply := flags.Bool("apply", false, "write settings and install the local helper")
	if err := flags.Parse(arguments[1:]); err != nil {
		return err
	}
	executable, err := os.Executable()
	if err != nil {
		return fmt.Errorf("find current executable: %w", err)
	}
	plan, err := hooks.BuildInstallPlan(hooks.InstallOptions{
		Provider: provider, ConfigPath: *configPath, Executable: executable,
	})
	if err != nil {
		return err
	}
	fmt.Printf("%s hooks: %d new entries in %s\n", provider, plan.EntriesAdded(), plan.SettingsFile())
	fmt.Printf("local helper: %s\n", plan.HelperFile())
	fmt.Println("Bridge credentials remain in the private DualMeter config; they are not written to provider settings.")
	if !*apply {
		fmt.Println("Preview only. Re-run with --apply to install these user-wide hooks.")
		return nil
	}
	backup, err := plan.Apply()
	if err != nil {
		return err
	}
	if backup != "" {
		fmt.Printf("Backed up existing settings to %s\n", backup)
	}
	fmt.Printf("Installed %s lifecycle hooks.\n", provider)
	if provider == hooks.ProviderCodex {
		fmt.Println("Open /hooks in Codex to review and trust the new command hooks before they can run.")
	}
	return nil
}

func runHookUninstall(arguments []string) error {
	if len(arguments) == 0 {
		return errors.New("usage: dualmeter hooks uninstall <claude|codex> [--apply]")
	}
	provider, err := hooks.ParseProvider(arguments[0])
	if err != nil {
		return err
	}
	flags := flag.NewFlagSet("hooks uninstall", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	apply := flags.Bool("apply", false, "write the settings removal")
	if err := flags.Parse(arguments[1:]); err != nil {
		return err
	}
	plan, err := hooks.BuildRemovePlan(provider, "")
	if err != nil {
		return err
	}
	fmt.Printf("%s hooks: %d entries scheduled for removal from %s\n", provider, plan.EntriesRemoved(), plan.SettingsFile())
	if !*apply {
		fmt.Println("Preview only. Re-run with --apply to remove only DualMeter's hook entries.")
		return nil
	}
	backup, err := plan.Apply()
	if err != nil {
		return err
	}
	if backup != "" {
		fmt.Printf("Backed up existing settings to %s\n", backup)
	}
	fmt.Printf("Removed %s lifecycle hooks. The inert local helper is retained in case the other provider still uses it.\n", provider)
	return nil
}

func runHookStatus(arguments []string) error {
	flags := flag.NewFlagSet("hooks status", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	for _, provider := range []hooks.Provider{hooks.ProviderClaude, hooks.ProviderCodex} {
		path, err := hooks.SettingsPath(provider)
		if err != nil {
			return err
		}
		entries, err := hooks.InstalledEntries(provider, path)
		if err != nil {
			return err
		}
		state := "not installed"
		if entries > 0 {
			state = fmt.Sprintf("installed (%d entries)", entries)
		}
		fmt.Printf("%s: %s\n", provider, state)
	}
	return nil
}

func runHookEmit(arguments []string) error {
	flags := flag.NewFlagSet("hook emit", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	configPath := flags.String("config", config.DefaultPath(), "bridge config path")
	providerValue := flags.String("provider", "", "claude or codex")
	stateValue := flags.String("state", "", "activity state")
	detail := flags.String("detail", "", "privacy-safe state detail")
	ttl := flags.Int("ttl", 90, "event ttl in seconds")
	quiet := flags.Bool("quiet", false, "ignore bridge errors so hooks never interrupt an agent")
	source := flags.String("source", "", "event source marker")
	detectToolFailure := flags.Bool("detect-tool-failure", false, "emit only when Codex reports a structured tool failure")
	if err := flags.Parse(arguments); err != nil {
		return err
	}
	provider, err := hooks.ParseProvider(*providerValue)
	if err != nil {
		return quietError(*quiet, err)
	}
	state := dashboard.ActivityState(*stateValue)
	if !dashboard.ValidState(state) {
		return quietError(*quiet, fmt.Errorf("invalid activity state %q", *stateValue))
	}
	if *source != sourceMarkerForCLI() {
		return quietError(*quiet, errors.New("event source marker is required"))
	}
	if *detectToolFailure && !hooks.CodexToolFailed(os.Stdin) {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	err = hooks.Emit(ctx, *configPath, hooks.Event{
		Provider: provider, State: state, Detail: *detail, TTLSeconds: *ttl,
	})
	return quietError(*quiet, err)
}

func sourceMarkerForCLI() string { return "dualmeter" }

func quietError(quiet bool, err error) error {
	if quiet {
		return nil
	}
	return err
}

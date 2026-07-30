// Package hooks installs and emits the small, local lifecycle events that let
// DualMeter reflect real Claude Code and Codex activity. It deliberately keeps
// provider settings free of the bridge access token.
package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dualmeter/internal/config"
	"dualmeter/internal/dashboard"
)

const sourceMarker = "dualmeter"

// Provider identifies the client whose lifecycle state is being reported.
type Provider string

const (
	ProviderClaude Provider = "claude"
	ProviderCodex  Provider = "codex"
)

// ParseProvider validates a supported lifecycle-hook provider.
func ParseProvider(value string) (Provider, error) {
	switch Provider(value) {
	case ProviderClaude, ProviderCodex:
		return Provider(value), nil
	default:
		return "", fmt.Errorf("provider must be claude or codex")
	}
}

// SettingsPath returns the user-wide hook configuration file for a provider.
// These locations intentionally leave project repositories untouched.
func SettingsPath(provider Provider) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	switch provider {
	case ProviderClaude:
		return filepath.Join(home, ".claude", "settings.json"), nil
	case ProviderCodex:
		return filepath.Join(home, ".codex", "hooks.json"), nil
	default:
		return "", fmt.Errorf("unknown provider %q", provider)
	}
}

// HelperPath is a stable private location for the small event executable. The
// helper can be called by an agent even when DualMeter was initially run with
// `go run`, whose temporary executable is not a durable hook target.
func HelperPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "hooks", "dualmeter-hook")
}

type hookSpec struct {
	event         string
	state         dashboard.ActivityState
	detail        string
	ttlSeconds    int
	detectFailure bool
}

func specs(provider Provider) []hookSpec {
	common := []hookSpec{
		{event: "UserPromptSubmit", state: dashboard.StateThinking, detail: "prompt", ttlSeconds: 120},
		{event: "PreToolUse", state: dashboard.StateWorking, detail: "tool", ttlSeconds: 120},
		{event: "PermissionRequest", state: dashboard.StateAttention, detail: "approval", ttlSeconds: 120},
		{event: "Stop", state: dashboard.StateCompleted, detail: "done", ttlSeconds: 12},
	}
	if provider == ProviderClaude {
		return append(common,
			hookSpec{event: "PostToolUseFailure", state: dashboard.StateError, detail: "tool", ttlSeconds: 12},
			hookSpec{event: "StopFailure", state: dashboard.StateError, detail: "turn", ttlSeconds: 45},
		)
	}
	return append(common, hookSpec{
		event: "PostToolUse", state: dashboard.StateError, detail: "tool", ttlSeconds: 12, detectFailure: true,
	})
}

// InstallOptions locates all files that an opt-in installer may affect. Tests
// supply temporary paths; the CLI uses the default user-wide settings path.
type InstallOptions struct {
	Provider     Provider
	ConfigPath   string
	SettingsPath string
	Executable   string
}

// InstallPlan contains the resulting settings document but does not write
// anything until Apply is called.
type InstallPlan struct {
	options InstallOptions
	after   []byte
	entries int
}

// BuildInstallPlan validates the existing files and produces an idempotent
// user-settings merge without changing the filesystem.
func BuildInstallPlan(options InstallOptions) (InstallPlan, error) {
	if _, err := ParseProvider(string(options.Provider)); err != nil {
		return InstallPlan{}, err
	}
	if options.ConfigPath == "" {
		return InstallPlan{}, errors.New("bridge config path is required")
	}
	if options.SettingsPath == "" {
		path, err := SettingsPath(options.Provider)
		if err != nil {
			return InstallPlan{}, err
		}
		options.SettingsPath = path
	}
	cfg, err := config.Load(options.ConfigPath)
	if err != nil {
		return InstallPlan{}, fmt.Errorf("read bridge config: %w", err)
	}
	if cfg.AccessToken == "" {
		return InstallPlan{}, errors.New("bridge config has no access token")
	}

	document, _, _, err := readDocument(options.SettingsPath)
	if err != nil {
		return InstallPlan{}, err
	}
	entries := 0
	for _, spec := range specs(options.Provider) {
		command := hookCommand(HelperPath(options.ConfigPath), options.ConfigPath, options.Provider, spec)
		added, err := addCommand(document, spec.event, command)
		if err != nil {
			return InstallPlan{}, fmt.Errorf("update %s hooks: %w", options.Provider, err)
		}
		if added {
			entries++
		}
	}
	after, err := marshalDocument(document)
	if err != nil {
		return InstallPlan{}, err
	}
	return InstallPlan{options: options, after: after, entries: entries}, nil
}

func hookCommand(helperPath, configPath string, provider Provider, spec hookSpec) string {
	parts := []string{
		shellQuote(helperPath),
		"hook", "emit",
		"--quiet",
		"--source", sourceMarker,
		"--config", shellQuote(configPath),
		"--provider", string(provider),
		"--state", string(spec.state),
		"--detail", shellQuote(spec.detail),
		"--ttl", fmt.Sprintf("%d", spec.ttlSeconds),
	}
	if spec.detectFailure {
		parts = append(parts, "--detect-tool-failure")
	}
	return strings.Join(parts, " ")
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}

// EntriesAdded is the number of hooks that would be newly installed. It is
// zero when the requested provider is already installed.
func (plan InstallPlan) EntriesAdded() int { return plan.entries }

// SettingsFile returns the only provider settings file this plan touches.
func (plan InstallPlan) SettingsFile() string { return plan.options.SettingsPath }

// HelperFile returns the local executable invoked by the installed hooks.
func (plan InstallPlan) HelperFile() string { return HelperPath(plan.options.ConfigPath) }

// Apply copies a private helper and atomically writes the planned settings
// merge. Existing settings are backed up first; neither the config nor its
// display access token is copied into provider settings.
func (plan InstallPlan) Apply() (string, error) {
	if plan.options.Executable == "" {
		return "", errors.New("current DualMeter executable is required to install hooks")
	}
	if err := copyExecutable(plan.options.Executable, plan.HelperFile()); err != nil {
		return "", err
	}
	if plan.entries == 0 {
		return "", nil
	}
	backup, err := backupFile(plan.SettingsFile())
	if err != nil {
		return "", err
	}
	if err := writeAtomic(plan.SettingsFile(), plan.after); err != nil {
		return "", err
	}
	return backup, nil
}

// RemovePlan is the reversible counterpart to InstallPlan. It removes only
// commands marked as DualMeter commands, preserving all unrelated hooks.
type RemovePlan struct {
	settingsPath string
	after        []byte
	entries      int
}

// BuildRemovePlan prepares a no-write removal for one provider.
func BuildRemovePlan(provider Provider, settingsPath string) (RemovePlan, error) {
	if _, err := ParseProvider(string(provider)); err != nil {
		return RemovePlan{}, err
	}
	if settingsPath == "" {
		path, err := SettingsPath(provider)
		if err != nil {
			return RemovePlan{}, err
		}
		settingsPath = path
	}
	document, _, _, err := readDocument(settingsPath)
	if err != nil {
		return RemovePlan{}, err
	}
	removed, err := removeCommands(document)
	if err != nil {
		return RemovePlan{}, fmt.Errorf("update %s hooks: %w", provider, err)
	}
	after, err := marshalDocument(document)
	if err != nil {
		return RemovePlan{}, err
	}
	return RemovePlan{settingsPath: settingsPath, after: after, entries: removed}, nil
}

func (plan RemovePlan) EntriesRemoved() int  { return plan.entries }
func (plan RemovePlan) SettingsFile() string { return plan.settingsPath }

// Apply atomically applies the planned settings removal. The private helper is
// intentionally left inert in place: it may still be used by the other
// provider, and it contains no token or provider configuration.
func (plan RemovePlan) Apply() (string, error) {
	if plan.entries == 0 {
		return "", nil
	}
	backup, err := backupFile(plan.settingsPath)
	if err != nil {
		return "", err
	}
	if err := writeAtomic(plan.settingsPath, plan.after); err != nil {
		return "", err
	}
	return backup, nil
}

// InstalledEntries reports how many DualMeter commands currently appear in a
// provider settings file. It is used by the status command and tests.
func InstalledEntries(provider Provider, settingsPath string) (int, error) {
	if _, err := ParseProvider(string(provider)); err != nil {
		return 0, err
	}
	if settingsPath == "" {
		path, err := SettingsPath(provider)
		if err != nil {
			return 0, err
		}
		settingsPath = path
	}
	document, _, _, err := readDocument(settingsPath)
	if err != nil {
		return 0, err
	}
	return countCommands(document)
}

type document map[string]json.RawMessage

func readDocument(path string) (document, []byte, bool, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return document{}, nil, false, nil
	}
	if err != nil {
		return nil, nil, false, fmt.Errorf("read hook settings %q: %w", path, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return document{}, data, true, nil
	}
	var result document
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, nil, false, fmt.Errorf("parse hook settings %q: %w", path, err)
	}
	if result == nil {
		return nil, nil, false, fmt.Errorf("hook settings %q must contain a JSON object", path)
	}
	return result, data, true, nil
}

func marshalDocument(value document) ([]byte, error) {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode hook settings: %w", err)
	}
	return append(data, '\n'), nil
}

func eventGroups(value document) (map[string]json.RawMessage, error) {
	raw, ok := value["hooks"]
	if !ok {
		return map[string]json.RawMessage{}, nil
	}
	var events map[string]json.RawMessage
	if err := json.Unmarshal(raw, &events); err != nil || events == nil {
		return nil, errors.New("hooks must be a JSON object")
	}
	return events, nil
}

func saveEventGroups(value document, events map[string]json.RawMessage) error {
	if len(events) == 0 {
		delete(value, "hooks")
		return nil
	}
	raw, err := json.Marshal(events)
	if err != nil {
		return err
	}
	value["hooks"] = raw
	return nil
}

func addCommand(value document, event, command string) (bool, error) {
	events, err := eventGroups(value)
	if err != nil {
		return false, err
	}
	groups, err := decodeGroups(events[event])
	if err != nil {
		return false, fmt.Errorf("parse %s groups: %w", event, err)
	}
	for _, group := range groups {
		found, err := groupContainsCommand(group, command)
		if err != nil {
			return false, err
		}
		if found {
			return false, nil
		}
	}
	handler, err := json.Marshal(map[string]string{"type": "command", "command": command})
	if err != nil {
		return false, err
	}
	group, err := json.Marshal(map[string]json.RawMessage{
		"hooks": mustJSON([]json.RawMessage{handler}),
	})
	if err != nil {
		return false, err
	}
	groups = append(groups, group)
	events[event] = mustJSON(groups)
	return true, saveEventGroups(value, events)
}

func decodeGroups(raw json.RawMessage) ([]json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var groups []json.RawMessage
	if err := json.Unmarshal(raw, &groups); err != nil {
		return nil, err
	}
	return groups, nil
}

func groupContainsCommand(raw json.RawMessage, command string) (bool, error) {
	commands, err := groupCommands(raw)
	if err != nil {
		return false, err
	}
	for _, candidate := range commands {
		if candidate == command {
			return true, nil
		}
	}
	return false, nil
}

func groupCommands(raw json.RawMessage) ([]string, error) {
	var group map[string]json.RawMessage
	if err := json.Unmarshal(raw, &group); err != nil {
		return nil, err
	}
	handlers, err := decodeHandlers(group["hooks"])
	if err != nil {
		return nil, err
	}
	var commands []string
	for _, handler := range handlers {
		command, _, err := handlerCommand(handler)
		if err != nil {
			return nil, err
		}
		if command != "" {
			commands = append(commands, command)
		}
	}
	return commands, nil
}

func decodeHandlers(raw json.RawMessage) ([]json.RawMessage, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var handlers []json.RawMessage
	if err := json.Unmarshal(raw, &handlers); err != nil {
		return nil, err
	}
	return handlers, nil
}

func handlerCommand(raw json.RawMessage) (string, bool, error) {
	var handler map[string]json.RawMessage
	if err := json.Unmarshal(raw, &handler); err != nil {
		return "", false, err
	}
	var command string
	if rawCommand, ok := handler["command"]; ok {
		if err := json.Unmarshal(rawCommand, &command); err != nil {
			return "", false, err
		}
	}
	return command, isDualMeterCommand(command), nil
}

func isDualMeterCommand(command string) bool {
	return strings.Contains(command, " hook emit ") && strings.Contains(command, "--source "+sourceMarker)
}

func removeCommands(value document) (int, error) {
	events, err := eventGroups(value)
	if err != nil {
		return 0, err
	}
	removed := 0
	for event, raw := range events {
		groups, err := decodeGroups(raw)
		if err != nil {
			return 0, fmt.Errorf("parse %s groups: %w", event, err)
		}
		keptGroups := make([]json.RawMessage, 0, len(groups))
		for _, groupRaw := range groups {
			group, err := removeGroupCommands(groupRaw, &removed)
			if err != nil {
				return 0, err
			}
			if len(group) != 0 {
				keptGroups = append(keptGroups, group)
			}
		}
		if len(keptGroups) == 0 {
			delete(events, event)
		} else {
			events[event] = mustJSON(keptGroups)
		}
	}
	if err := saveEventGroups(value, events); err != nil {
		return 0, err
	}
	return removed, nil
}

func removeGroupCommands(raw json.RawMessage, removed *int) (json.RawMessage, error) {
	var group map[string]json.RawMessage
	if err := json.Unmarshal(raw, &group); err != nil {
		return nil, err
	}
	handlers, err := decodeHandlers(group["hooks"])
	if err != nil {
		return nil, err
	}
	kept := make([]json.RawMessage, 0, len(handlers))
	for _, handler := range handlers {
		_, own, err := handlerCommand(handler)
		if err != nil {
			return nil, err
		}
		if own {
			(*removed)++
			continue
		}
		kept = append(kept, handler)
	}
	if len(kept) == 0 {
		return nil, nil
	}
	group["hooks"] = mustJSON(kept)
	return mustJSON(group), nil
}

func countCommands(value document) (int, error) {
	events, err := eventGroups(value)
	if err != nil {
		return 0, err
	}
	count := 0
	for event, raw := range events {
		groups, err := decodeGroups(raw)
		if err != nil {
			return 0, fmt.Errorf("parse %s groups: %w", event, err)
		}
		for _, group := range groups {
			var groupValue map[string]json.RawMessage
			if err := json.Unmarshal(group, &groupValue); err != nil {
				return 0, err
			}
			handlers, err := decodeHandlers(groupValue["hooks"])
			if err != nil {
				return 0, err
			}
			for _, handler := range handlers {
				_, own, err := handlerCommand(handler)
				if err != nil {
					return 0, err
				}
				if own {
					count++
				}
			}
		}
	}
	return count, nil
}

func mustJSON(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func copyExecutable(source, destination string) error {
	input, err := os.Open(source)
	if err != nil {
		return fmt.Errorf("open DualMeter executable: %w", err)
	}
	defer input.Close()
	if err := os.MkdirAll(filepath.Dir(destination), 0o700); err != nil {
		return fmt.Errorf("create hooks directory: %w", err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(destination), ".dualmeter-hook-*")
	if err != nil {
		return fmt.Errorf("create helper: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := io.Copy(temporary, input); err != nil {
		temporary.Close()
		return fmt.Errorf("copy helper: %w", err)
	}
	if err := temporary.Chmod(0o700); err != nil {
		temporary.Close()
		return fmt.Errorf("set helper permissions: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close helper: %w", err)
	}
	if err := os.Rename(temporaryPath, destination); err != nil {
		return fmt.Errorf("install helper: %w", err)
	}
	return nil
}

func backupFile(path string) (string, error) {
	input, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("open hook settings for backup: %w", err)
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil {
		return "", fmt.Errorf("stat hook settings: %w", err)
	}
	stamp := time.Now().UTC().Format("20060102T150405Z")
	backup := ""
	var output *os.File
	for suffix := 0; ; suffix++ {
		candidate := path + ".dualmeter." + stamp
		if suffix > 0 {
			candidate += fmt.Sprintf("-%02d", suffix)
		}
		candidate += ".bak"
		output, err = os.OpenFile(candidate, os.O_WRONLY|os.O_CREATE|os.O_EXCL, info.Mode().Perm())
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("create hook settings backup: %w", err)
		}
		backup = candidate
		break
	}
	if _, err := io.Copy(output, input); err != nil {
		output.Close()
		return "", fmt.Errorf("write hook settings backup: %w", err)
	}
	if err := output.Close(); err != nil {
		return "", fmt.Errorf("close hook settings backup: %w", err)
	}
	return backup, nil
}

func writeAtomic(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat hook settings: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create hook settings directory: %w", err)
	}
	temporary, err := os.OpenFile(filepath.Join(filepath.Dir(path), ".dualmeter-hooks.tmp"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return fmt.Errorf("create temporary hook settings: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return fmt.Errorf("write hook settings: %w", err)
	}
	if err := temporary.Close(); err != nil {
		return fmt.Errorf("close hook settings: %w", err)
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("replace hook settings: %w", err)
	}
	return nil
}

// Event is the privacy-safe state sent by the helper to the local bridge.
type Event struct {
	Provider   Provider
	State      dashboard.ActivityState
	Detail     string
	TTLSeconds int
}

// Emit sends one lifecycle event to the local bridge using the token from the
// existing owner-only DualMeter configuration. The token never leaves this
// process except in the HTTP authorization header to localhost.
func Emit(ctx context.Context, configPath string, event Event) error {
	if _, err := ParseProvider(string(event.Provider)); err != nil {
		return err
	}
	if !dashboard.ValidState(event.State) {
		return fmt.Errorf("invalid activity state %q", event.State)
	}
	if event.TTLSeconds < 1 || event.TTLSeconds > 3600 {
		return errors.New("event ttl must be between 1 and 3600 seconds")
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		return fmt.Errorf("read bridge config: %w", err)
	}
	if cfg.AccessToken == "" {
		return errors.New("bridge config has no access token")
	}
	endpoint, err := localEndpoint(cfg.Listen)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{
		"state": event.State, "detail": event.Detail, "ttl_seconds": event.TTLSeconds,
	})
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/api/v1/events/"+string(event.Provider), bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build event request: %w", err)
	}
	request.Header.Set("Authorization", "Bearer "+cfg.AccessToken)
	request.Header.Set("Content-Type", "application/json")
	response, err := (&http.Client{Timeout: 2 * time.Second}).Do(request)
	if err != nil {
		return fmt.Errorf("send activity event: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		return fmt.Errorf("bridge rejected activity event: %s", response.Status)
	}
	return nil
}

func localEndpoint(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("parse bridge listen address %q: %w", listen, err)
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "[::]" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

// CodexToolFailed inspects the documented PostToolUse payload without reading
// task text. It recognizes only structured failure signals, avoiding false
// errors from an ordinary tool result that merely contains the word "error".
func CodexToolFailed(input io.Reader) bool {
	var payload map[string]any
	decoder := json.NewDecoder(io.LimitReader(input, 256*1024))
	if err := decoder.Decode(&payload); err != nil {
		return false
	}
	response, ok := payload["tool_response"]
	return ok && containsFailure(response, 0)
}

func containsFailure(value any, depth int) bool {
	if depth > 6 {
		return false
	}
	switch current := value.(type) {
	case []any:
		for _, item := range current {
			if containsFailure(item, depth+1) {
				return true
			}
		}
	case map[string]any:
		for _, key := range []string{"exit_code", "exitCode"} {
			if exit, ok := number(current[key]); ok && exit != 0 {
				return true
			}
		}
		for _, key := range []string{"success", "ok"} {
			if value, ok := current[key].(bool); ok && !value {
				return true
			}
		}
		for _, key := range []string{"is_error", "isError"} {
			if value, ok := current[key].(bool); ok && value {
				return true
			}
		}
		for _, value := range current {
			if containsFailure(value, depth+1) {
				return true
			}
		}
	}
	return false
}

func number(value any) (float64, bool) {
	switch number := value.(type) {
	case float64:
		return number, true
	case float32:
		return float64(number), true
	case int:
		return float64(number), true
	case int64:
		return float64(number), true
	case json.Number:
		result, err := number.Float64()
		return result, err == nil
	default:
		return 0, false
	}
}

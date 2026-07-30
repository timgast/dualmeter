package providers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"time"

	"dualmeter/internal/dashboard"
)

type CodexOptions struct {
	AppServerBinary string
	LimitID         string
	Timeout         time.Duration
}

func ProbeCodex(ctx context.Context, options CodexOptions, now time.Time) (dashboard.Provider, error) {
	binary, err := codexBinary(options.AppServerBinary)
	if err != nil {
		return dashboard.Provider{}, err
	}
	if options.Timeout <= 0 {
		options.Timeout = 5 * time.Second
	}
	probeCtx, cancel := context.WithTimeout(ctx, options.Timeout)
	defer cancel()

	command := exec.CommandContext(probeCtx, binary, "app-server", "--listen", "stdio://")
	var stderr bytes.Buffer
	command.Stderr = &stderr
	stdin, err := command.StdinPipe()
	if err != nil {
		return dashboard.Provider{}, fmt.Errorf("open Codex app-server stdin: %w", err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		return dashboard.Provider{}, fmt.Errorf("open Codex app-server stdout: %w", err)
	}
	if err := command.Start(); err != nil {
		return dashboard.Provider{}, fmt.Errorf("start Codex app-server: %w", err)
	}
	defer func() {
		_ = stdin.Close()
		if command.Process != nil {
			_ = command.Process.Kill()
		}
		_ = command.Wait()
	}()

	encoder := json.NewEncoder(stdin)
	if err := encoder.Encode(appServerInitializeRequest()); err != nil {
		return dashboard.Provider{}, fmt.Errorf("initialize Codex app-server: %w", err)
	}
	if err := encoder.Encode(map[string]any{"id": "dualmeter-rate-limits", "method": "account/rateLimits/read"}); err != nil {
		return dashboard.Provider{}, fmt.Errorf("request Codex rate limits: %w", err)
	}

	type outcome struct {
		provider dashboard.Provider
		err      error
	}
	result := make(chan outcome, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 4096), 1024*1024)
		for scanner.Scan() {
			var response struct {
				ID     string          `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &response); err != nil || response.ID != "dualmeter-rate-limits" {
				continue
			}
			if len(response.Error) > 0 && string(response.Error) != "null" {
				result <- outcome{err: errors.New("Codex app-server rejected rate-limit read")}
				return
			}
			provider, err := CodexProviderFromAppServer(response.Result, options.LimitID, now)
			result <- outcome{provider: provider, err: err}
			return
		}
		if err := scanner.Err(); err != nil {
			result <- outcome{err: fmt.Errorf("read Codex app-server: %w", err)}
			return
		}
		result <- outcome{err: errors.New("Codex app-server returned no rate limits")}
	}()

	select {
	case completed := <-result:
		return completed.provider, completed.err
	case <-probeCtx.Done():
		return dashboard.Provider{}, errors.New("Codex app-server rate-limit read timed out")
	}
}

func appServerInitializeRequest() map[string]any {
	return map[string]any{
		"id":     "dualmeter-initialize",
		"method": "initialize",
		"params": map[string]any{
			"clientInfo": map[string]string{"name": "dualmeter", "version": "0.1"},
			"capabilities": map[string]any{
				"experimentalApi":           true,
				"requestAttestation":        false,
				"optOutNotificationMethods": []string{},
			},
		},
	}
}

func CodexProviderFromAppServer(data json.RawMessage, preferredLimitID string, now time.Time) (dashboard.Provider, error) {
	var result struct {
		RateLimits            json.RawMessage            `json:"rateLimits"`
		RateLimitsByLimitID   map[string]json.RawMessage `json:"rateLimitsByLimitId"`
		RateLimitResetCredits json.RawMessage            `json:"rateLimitResetCredits"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return dashboard.Provider{}, fmt.Errorf("decode Codex rate limits: %w", err)
	}
	raw := result.RateLimits
	if preferredLimitID != "" {
		raw = result.RateLimitsByLimitID[preferredLimitID]
	} else if len(raw) == 0 {
		for _, candidate := range result.RateLimitsByLimitID {
			raw = candidate
			break
		}
	}
	if len(raw) == 0 || string(raw) == "null" {
		return dashboard.Provider{}, errors.New("Codex did not provide an eligible rate-limit window")
	}

	var limits struct {
		LimitName string `json:"limitName"`
		Primary   struct {
			UsedPercent        json.RawMessage `json:"usedPercent"`
			ResetsAt           json.RawMessage `json:"resetsAt"`
			WindowDurationMins json.RawMessage `json:"windowDurationMins"`
		} `json:"primary"`
		Secondary struct {
			UsedPercent        json.RawMessage `json:"usedPercent"`
			ResetsAt           json.RawMessage `json:"resetsAt"`
			WindowDurationMins json.RawMessage `json:"windowDurationMins"`
		} `json:"secondary"`
	}
	if err := json.Unmarshal(raw, &limits); err != nil {
		return dashboard.Provider{}, fmt.Errorf("decode Codex rate-limit window: %w", err)
	}
	primary, primaryAvailable := codexUsageWindow(limits.Primary.UsedPercent, limits.Primary.ResetsAt)
	secondary, secondaryAvailable := codexUsageWindow(limits.Secondary.UsedPercent, limits.Secondary.ResetsAt)
	if !primaryAvailable && !secondaryAvailable {
		return dashboard.Provider{}, errors.New("Codex primary rate-limit window unavailable")
	}
	session, weekly := codexUsageWindows(
		primary, primaryAvailable, limits.Primary.WindowDurationMins,
		secondary, secondaryAvailable, limits.Secondary.WindowDurationMins,
	)
	bankedResets := codexBankedResets(result.RateLimitResetCredits)
	return dashboard.Provider{
		Health:       dashboard.HealthOK,
		Status:       dashboard.StateIdle,
		StatusDetail: "rate_limits",
		UpdatedAt:    now.Unix(),
		LimitName:    limits.LimitName,
		Session:      session,
		Weekly:       weekly,
		BankedResets: bankedResets,
	}, nil
}

func codexUsageWindows(
	primary dashboard.UsageWindow, primaryAvailable bool, primaryDurationRaw json.RawMessage,
	secondary dashboard.UsageWindow, secondaryAvailable bool, secondaryDurationRaw json.RawMessage,
) (dashboard.UsageWindow, dashboard.UsageWindow) {
	primaryDuration, primaryDurationErr := jsonInteger(primaryDurationRaw)
	secondaryDuration, secondaryDurationErr := jsonInteger(secondaryDurationRaw)

	// Older app-server versions did not include duration. Preserve their stable
	// primary=session, secondary=weekly convention in that case.
	if primaryDurationErr != nil && secondaryDurationErr != nil {
		return availableWindow(primary, primaryAvailable), availableWindow(secondary, secondaryAvailable)
	}

	var session, weekly dashboard.UsageWindow
	assign := func(window dashboard.UsageWindow, available bool, durationMinutes int64) {
		if !available {
			return
		}
		if durationMinutes >= 24*60 {
			weekly = window
			return
		}
		session = window
	}
	assign(primary, primaryAvailable, primaryDuration)
	assign(secondary, secondaryAvailable, secondaryDuration)
	return session, weekly
}

func availableWindow(window dashboard.UsageWindow, available bool) dashboard.UsageWindow {
	if !available {
		return dashboard.UsageWindow{}
	}
	return window
}

func codexBankedResets(raw json.RawMessage) dashboard.BankedResets {
	if len(raw) == 0 || string(raw) == "null" {
		return dashboard.BankedResets{}
	}
	var credits struct {
		AvailableCount json.RawMessage `json:"availableCount"`
	}
	if err := json.Unmarshal(raw, &credits); err != nil {
		return dashboard.BankedResets{}
	}
	count, err := jsonInteger(credits.AvailableCount)
	if err != nil {
		return dashboard.BankedResets{}
	}
	return dashboard.BankedResets{Available: true, Count: max(0, int(count))}
}

func codexUsageWindow(percentRaw, resetRaw json.RawMessage) (dashboard.UsageWindow, bool) {
	percent, err := jsonNumber(percentRaw)
	if err != nil {
		return dashboard.UsageWindow{}, false
	}
	reset, _ := jsonInteger(resetRaw)
	return dashboard.UsageWindow{Available: true, UsedPercent: max(0, min(100, int(percent+0.5))), ResetsAt: reset}, true
}

func jsonNumber(raw json.RawMessage) (float64, error) {
	var number float64
	if err := json.Unmarshal(raw, &number); err == nil {
		return number, nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return 0, errors.New("number unavailable")
	}
	return strconv.ParseFloat(text, 64)
}

func jsonInteger(raw json.RawMessage) (int64, error) {
	value, err := jsonNumber(raw)
	if err != nil {
		return 0, err
	}
	return int64(value), nil
}

func codexBinary(configured string) (string, error) {
	if configured != "" {
		return configured, nil
	}
	if found, err := exec.LookPath("codex"); err == nil {
		return found, nil
	}
	for _, macApp := range []string{
		"/Applications/Codex.app/Contents/Resources/codex",
		"/Applications/ChatGPT.app/Contents/Resources/codex",
	} {
		if info, err := os.Stat(macApp); err == nil && !info.IsDir() {
			return macApp, nil
		}
	}
	return "", errors.New("Codex CLI/app-server binary unavailable")
}

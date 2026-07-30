package config

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

type FableConfig struct {
	Available   bool   `json:"available"`
	Mode        string `json:"mode"`
	UsedPercent int    `json:"used_percent"`
	CapPercent  int    `json:"cap_percent"`
}

type BankedResetsConfig struct {
	Available bool `json:"available"`
	Count     int  `json:"count"`
}

type ClaudeConfig struct {
	Enabled         bool   `json:"enabled"`
	Model           string `json:"model"`
	KeychainService string `json:"keychain_service"`
	CredentialsPath string `json:"credentials_path"`
}

type CodexConfig struct {
	Enabled         bool   `json:"enabled"`
	AppServerBinary string `json:"app_server_binary"`
	LimitID         string `json:"limit_id"`
}

type Config struct {
	Listen         string       `json:"listen"`
	AccessToken    string       `json:"access_token"`
	RefreshSeconds int          `json:"refresh_seconds"`
	Claude         ClaudeConfig `json:"claude"`
	Codex          CodexConfig  `json:"codex"`
	Extras         struct {
		ClaudeFable       FableConfig        `json:"claude_fable"`
		CodexBankedResets BankedResetsConfig `json:"codex_banked_resets"`
	} `json:"extras"`
}

func DefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "dualmeter.json"
	}
	return filepath.Join(dir, "dualmeter", "config.json")
}

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	if cfg.Listen == "" {
		cfg.Listen = "127.0.0.1:8787"
	}
	if cfg.RefreshSeconds <= 0 {
		cfg.RefreshSeconds = 60
	}
	if cfg.Claude.KeychainService == "" {
		cfg.Claude.KeychainService = "Claude Code-credentials"
	}
	return cfg, nil
}

// Initialize writes a private, LAN-ready configuration for a newly installed
// display bridge. It never overwrites an existing configuration or prints the
// display token, which must be copied only into the device setup portal.
func Initialize(path string) error {
	accessToken, err := newAccessToken()
	if err != nil {
		return fmt.Errorf("generate display token: %w", err)
	}
	cfg := Config{
		Listen:         "0.0.0.0:8787",
		AccessToken:    accessToken,
		RefreshSeconds: 60,
		Claude: ClaudeConfig{
			Enabled:         true,
			Model:           "claude-haiku-4-5-20251001",
			KeychainService: "Claude Code-credentials",
		},
		Codex: CodexConfig{Enabled: true},
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return fmt.Errorf("encode initial config: %w", err)
	}
	data = append(data, '\n')
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer file.Close()
	if _, err := file.Write(data); err != nil {
		return fmt.Errorf("write initial config: %w", err)
	}
	return nil
}

func newAccessToken() (string, error) {
	bytes := make([]byte, 32)
	if _, err := rand.Read(bytes); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(bytes), nil
}

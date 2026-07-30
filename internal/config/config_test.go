package config

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestInitializeCreatesPrivateLANConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.json")
	if err := Initialize(path); err != nil {
		t.Fatalf("Initialize() error = %v", err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if cfg.Listen != "0.0.0.0:8787" || cfg.AccessToken == "" {
		t.Fatalf("config = %+v, want LAN listener and token", cfg)
	}
	if !cfg.Claude.Enabled || !cfg.Codex.Enabled {
		t.Fatalf("initial provider config = %+v", cfg)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat() error = %v", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("config mode = %o, want owner-only", info.Mode().Perm())
	}
	if err := Initialize(path); !errors.Is(err, os.ErrExist) {
		t.Fatalf("second Initialize() error = %v, want already exists", err)
	}
}

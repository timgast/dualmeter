package service

import (
	"fmt"
	"net"

	"dualmeter/internal/config"
)

// LocalHealthURL converts the configured listener into a loopback probe. A
// display can still use the LAN listener, but service validation must not
// depend on Wi-Fi, mDNS, or a provider refresh succeeding.
func LocalHealthURL(configPath string) (string, error) {
	cfg, err := config.Load(configPath)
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

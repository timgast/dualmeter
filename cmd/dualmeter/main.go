package main

import (
	"context"
	"errors"
	"flag"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"dualmeter/internal/config"
	"dualmeter/internal/dashboard"
	"dualmeter/internal/httpapi"
	"dualmeter/internal/providers"
)

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "hooks" || os.Args[1] == "hook") {
		if err := runHookCommand(os.Args[1], os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "service" {
		if err := runServiceCommand(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}

	configPath := flag.String("config", config.DefaultPath(), "path to DualMeter JSON configuration")
	initialize := flag.Bool("init", false, "create a private, LAN-ready initial configuration")
	demo := flag.Bool("demo", false, "serve example data without contacting providers")
	flag.Parse()
	if *initialize {
		if err := config.Initialize(*configPath); err != nil {
			log.Fatalf("initialize config %q: %v", *configPath, err)
		}
		log.Printf("created private configuration at %s", *configPath)
		log.Printf("copy its display token only into the CYD Parameters page, then start DualMeter normally")
		return
	}

	now := time.Now()
	store := dashboard.NewStore(now)
	listen := "127.0.0.1:8787"
	accessToken := "dualmeter-demo-token"
	var poller providers.Poller
	var refresh time.Duration

	if *demo {
		seedDemo(store, now)
		log.Printf("demo mode is enabled; use token %q only for local preview", accessToken)
	} else {
		cfg, err := config.Load(*configPath)
		if err != nil {
			log.Fatalf("load config %q: %v\nCopy dualmeter.example.json to this location first.", *configPath, err)
		}
		if cfg.AccessToken == "" {
			log.Fatal("access_token must be configured; the dashboard endpoint is never anonymous")
		}
		if isLANBind(cfg.Listen) && cfg.AccessToken == "" {
			log.Fatal("a LAN listener requires access_token")
		}
		listen = cfg.Listen
		accessToken = cfg.AccessToken
		poller = providers.Poller{Config: cfg, Store: store}
		refresh = time.Duration(cfg.RefreshSeconds) * time.Second
	}

	server := &http.Server{
		Addr:              listen,
		Handler:           httpapi.New(store, accessToken),
		ReadHeaderTimeout: 5 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		log.Printf("DualMeter bridge listening on http://%s", listen)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("bridge server: %v", err)
		}
	}()

	if !*demo {
		// Keep the local dashboard available immediately after launch or wake.
		// Provider probes can wait on Wi-Fi, Keychain, or an app-server; they
		// must never delay the bridge listener that the display needs to recover.
		polls := make(chan time.Time, 1)
		polls <- now
		go func() {
			for {
				select {
				case pollAt := <-polls:
					poller.Poll(ctx, pollAt)
				case <-ctx.Done():
					return
				}
			}
		}()
		ticker := time.NewTicker(refresh)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				shutdown(server)
				return
			case tick := <-ticker.C:
				select {
				case polls <- tick:
				default:
					log.Printf("provider refresh still running; skipping overlapping poll")
				}
			}
		}
	}
	<-ctx.Done()
	shutdown(server)
}

func shutdown(server *http.Server) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		log.Printf("bridge shutdown: %v", err)
	}
}

func isLANBind(address string) bool {
	host, _, found := strings.Cut(address, ":")
	return found && host != "127.0.0.1" && host != "localhost" && host != "[::1]"
}

func seedDemo(store *dashboard.Store, now time.Time) {
	store.UpdateProvider("claude", dashboard.Provider{
		Health: dashboard.HealthOK, Status: dashboard.StateThinking, StatusDetail: "tool", UpdatedAt: now.Unix(), Model: "Claude Code",
		Session: dashboard.UsageWindow{Available: true, UsedPercent: 63, ResetsAt: now.Add(102 * time.Minute).Unix()},
		Weekly:  dashboard.UsageWindow{Available: true, UsedPercent: 41, ResetsAt: now.Add(104 * time.Hour).Unix()},
		Fable:   dashboard.Fable{Available: false},
	})
	store.UpdateProvider("codex", dashboard.Provider{
		Health: dashboard.HealthOK, Status: dashboard.StateWorking, StatusDetail: "editing", UpdatedAt: now.Unix(), Model: "Codex",
		Session:      dashboard.UsageWindow{Available: true, UsedPercent: 27, ResetsAt: now.Add(191 * time.Minute).Unix()},
		Weekly:       dashboard.UsageWindow{Available: true, UsedPercent: 54, ResetsAt: now.Add(67 * time.Hour).Unix()},
		BankedResets: dashboard.BankedResets{Available: false},
	})
}

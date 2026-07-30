package providers

import (
	"context"
	"log"
	"net/http"
	"sync"
	"time"

	"dualmeter/internal/config"
	"dualmeter/internal/dashboard"
)

type Poller struct {
	Config config.Config
	Store  *dashboard.Store
	Client *http.Client
}

func (p Poller) Poll(ctx context.Context, now time.Time) {
	var group sync.WaitGroup
	if p.Config.Claude.Enabled {
		group.Add(1)
		go func() {
			defer group.Done()
			provider, err := ProbeClaude(ctx, p.httpClient(), ClaudeOptions{
				Model:           p.Config.Claude.Model,
				KeychainService: p.Config.Claude.KeychainService,
				CredentialsPath: p.Config.Claude.CredentialsPath,
			}, now)
			if err != nil {
				log.Printf("Claude source unavailable: %v", err)
				p.Store.MarkFailure("claude", "source_unavailable", now)
				return
			}
			provider.Fable = dashboard.Fable{
				Available:   p.Config.Extras.ClaudeFable.Available,
				Mode:        p.Config.Extras.ClaudeFable.Mode,
				UsedPercent: p.Config.Extras.ClaudeFable.UsedPercent,
				CapPercent:  p.Config.Extras.ClaudeFable.CapPercent,
			}
			p.Store.UpdateProvider("claude", provider)
		}()
	}
	if p.Config.Codex.Enabled {
		group.Add(1)
		go func() {
			defer group.Done()
			provider, err := ProbeCodex(ctx, CodexOptions{
				AppServerBinary: p.Config.Codex.AppServerBinary,
				LimitID:         p.Config.Codex.LimitID,
			}, now)
			if err != nil {
				log.Printf("Codex source unavailable: %v", err)
				p.Store.MarkFailure("codex", "source_unavailable", now)
				return
			}
			if !provider.BankedResets.Available {
				provider.BankedResets = dashboard.BankedResets{
					Available: p.Config.Extras.CodexBankedResets.Available,
					Count:     p.Config.Extras.CodexBankedResets.Count,
				}
			}
			p.Store.UpdateProvider("codex", provider)
		}()
	}
	group.Wait()
}

func (p Poller) httpClient() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: 20 * time.Second}
}

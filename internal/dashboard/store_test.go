package dashboard

import (
	"testing"
	"time"
)

func TestMarkFailurePreservesLastGoodMetrics(t *testing.T) {
	now := time.Unix(100, 0)
	store := NewStore(now)
	store.UpdateProvider("claude", Provider{
		Health: HealthOK, Status: StateIdle, UpdatedAt: now.Unix(),
		Session: UsageWindow{Available: true, UsedPercent: 63},
	})
	store.MarkFailure("claude", "source_unavailable", now.Add(time.Minute))
	provider := store.Snapshot(now.Add(time.Minute)).Providers["claude"]
	if provider.Health != HealthStale {
		t.Fatalf("health = %q, want stale", provider.Health)
	}
	if provider.Session.UsedPercent != 63 {
		t.Fatalf("usage was discarded: %+v", provider.Session)
	}
	if provider.Status != StateError {
		t.Fatalf("status = %q, want error", provider.Status)
	}
}

func TestEventExpiresAndDoesNotOverrideError(t *testing.T) {
	now := time.Unix(100, 0)
	store := NewStore(now)
	store.UpdateProvider("codex", Provider{Health: HealthOK, Status: StateIdle})
	store.SetEvent("codex", Event{State: StateWorking, ExpiresAt: now.Add(time.Minute)})
	if got := store.Snapshot(now).Providers["codex"].Status; got != StateWorking {
		t.Fatalf("status = %q, want working", got)
	}
	store.MarkFailure("codex", "source_unavailable", now)
	if got := store.Snapshot(now).Providers["codex"].Status; got != StateError {
		t.Fatalf("status = %q, want error", got)
	}
	store.UpdateProvider("codex", Provider{Health: HealthOK, Status: StateIdle})
	if got := store.Snapshot(now.Add(2 * time.Minute)).Providers["codex"].Status; got != StateIdle {
		t.Fatalf("expired event status = %q, want idle", got)
	}
}

func TestSnapshotIncludesCurrentLocalTimezoneOffset(t *testing.T) {
	location := time.FixedZone("owner", -5*60*60)
	now := time.Date(2026, time.July, 28, 20, 0, 0, 0, location)
	store := NewStore(now)
	if got := store.Snapshot(now).TimezoneOffsetSeconds; got != -5*60*60 {
		t.Fatalf("timezone offset = %d, want -18000", got)
	}
}

package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dualmeter/internal/dashboard"
)

func TestDashboardRequiresToken(t *testing.T) {
	store := dashboard.NewStore(time.Unix(100, 0))
	server := New(store, "test-token")
	request := httptest.NewRequest(http.MethodGet, "/api/v1/dashboard", nil)
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusUnauthorized)
	}
}

func TestEventUpdatesDashboard(t *testing.T) {
	now := time.Unix(100, 0)
	store := dashboard.NewStore(now)
	store.UpdateProvider("codex", dashboard.Provider{Health: dashboard.HealthOK, Status: dashboard.StateIdle})
	server := New(store, "test-token")
	server.now = func() time.Time { return now }
	request := httptest.NewRequest(http.MethodPost, "/api/v1/events/codex", strings.NewReader(`{"state":"working","detail":"editing","ttl_seconds":60}`))
	request.Header.Set("Authorization", "Bearer test-token")
	response := httptest.NewRecorder()
	server.ServeHTTP(response, request)
	if response.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusAccepted)
	}
	provider := store.Snapshot(now).Providers["codex"]
	if provider.Status != dashboard.StateWorking || provider.StatusDetail != "editing" {
		t.Fatalf("provider = %+v", provider)
	}
}

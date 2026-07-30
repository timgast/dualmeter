package httpapi

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"dualmeter/internal/dashboard"
)

type Server struct {
	store *dashboard.Store
	token string
	now   func() time.Time
}

func New(store *dashboard.Store, token string) *Server {
	return &Server{store: store, token: token, now: time.Now}
}

func (s *Server) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	if request.URL.Path == "/healthz" && request.Method == http.MethodGet {
		writeJSON(writer, http.StatusOK, map[string]bool{"ok": true})
		return
	}
	if !s.authorized(request) {
		writeJSON(writer, http.StatusUnauthorized, map[string]string{"error": "unauthorized"})
		return
	}
	switch {
	case request.URL.Path == "/api/v1/dashboard" && request.Method == http.MethodGet:
		writeJSON(writer, http.StatusOK, s.store.Snapshot(s.now()))
	case strings.HasPrefix(request.URL.Path, "/api/v1/events/") && request.Method == http.MethodPost:
		s.handleEvent(writer, request)
	default:
		writeJSON(writer, http.StatusNotFound, map[string]string{"error": "not_found"})
	}
}

func (s *Server) authorized(request *http.Request) bool {
	if s.token == "" {
		return false
	}
	provided := request.Header.Get("X-DualMeter-Token")
	if provided == "" {
		provided = strings.TrimPrefix(request.Header.Get("Authorization"), "Bearer ")
	}
	return len(provided) == len(s.token) && subtle.ConstantTimeCompare([]byte(provided), []byte(s.token)) == 1
}

func (s *Server) handleEvent(writer http.ResponseWriter, request *http.Request) {
	name := strings.TrimPrefix(request.URL.Path, "/api/v1/events/")
	if name != "claude" && name != "codex" {
		writeJSON(writer, http.StatusNotFound, map[string]string{"error": "unknown_provider"})
		return
	}
	var payload struct {
		State      dashboard.ActivityState `json:"state"`
		Detail     string                  `json:"detail"`
		TTLSeconds int                     `json:"ttl_seconds"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&payload); err != nil || !dashboard.ValidState(payload.State) {
		writeJSON(writer, http.StatusBadRequest, map[string]string{"error": "invalid_event"})
		return
	}
	if payload.TTLSeconds == 0 {
		payload.TTLSeconds = 90
	}
	if payload.TTLSeconds < 1 || payload.TTLSeconds > 3600 {
		writeJSON(writer, http.StatusBadRequest, map[string]string{"error": "invalid_ttl"})
		return
	}
	now := s.now()
	s.store.SetEvent(name, dashboard.Event{
		State:     payload.State,
		Detail:    payload.Detail,
		ExpiresAt: now.Add(time.Duration(payload.TTLSeconds) * time.Second),
	})
	writeJSON(writer, http.StatusAccepted, map[string]any{"ok": true, "expires_at": now.Add(time.Duration(payload.TTLSeconds) * time.Second).Unix()})
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.Header().Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}

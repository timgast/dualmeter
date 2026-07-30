package dashboard

import (
	"sync"
	"time"
)

type Event struct {
	State     ActivityState
	Detail    string
	ExpiresAt time.Time
}

type Store struct {
	mu     sync.RWMutex
	base   Dashboard
	events map[string]Event
}

func NewStore(now time.Time) *Store {
	return &Store{base: NewDashboard(now), events: make(map[string]Event)}
}

func (s *Store) UpdateProvider(name string, provider Provider) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.base.Providers[name] = provider
}

func (s *Store) MarkFailure(name, code string, now time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()

	provider, exists := s.base.Providers[name]
	if !exists || provider.UpdatedAt == 0 {
		provider = UnavailableProvider()
		provider.Health = HealthError
	} else {
		provider.Health = HealthStale
	}
	provider.Status = StateError
	provider.StatusDetail = "source"
	provider.LastError = code
	s.base.Providers[name] = provider
}

func (s *Store) SetEvent(name string, event Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events[name] = event
}

func (s *Store) Snapshot(now time.Time) Dashboard {
	s.mu.Lock()
	defer s.mu.Unlock()

	_, offset := now.Zone()
	result := Dashboard{
		Schema:                s.base.Schema,
		GeneratedAt:           now.Unix(),
		TimezoneOffsetSeconds: offset,
		Providers:             make(map[string]Provider, len(s.base.Providers)),
	}
	for name, provider := range s.base.Providers {
		if event, ok := s.events[name]; ok {
			if !event.ExpiresAt.After(now) {
				delete(s.events, name)
			} else if provider.Health != HealthError && StatePriority(event.State) >= StatePriority(provider.Status) {
				provider.Status = event.State
				provider.StatusDetail = event.Detail
			}
		}
		result.Providers[name] = provider
	}
	return result
}

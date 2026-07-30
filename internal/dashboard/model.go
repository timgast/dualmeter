package dashboard

import "time"

const SchemaVersion = 1

type Health string

const (
	HealthOK          Health = "ok"
	HealthStale       Health = "stale"
	HealthError       Health = "error"
	HealthUnavailable Health = "unavailable"
)

type ActivityState string

const (
	StateSleep     ActivityState = "sleep"
	StateIdle      ActivityState = "idle"
	StateThinking  ActivityState = "thinking"
	StateWorking   ActivityState = "working"
	StateAttention ActivityState = "attention"
	StateCompleted ActivityState = "completed"
	StateLimited   ActivityState = "limited"
	StateError     ActivityState = "error"
	StateOffline   ActivityState = "offline"
)

var validStates = map[ActivityState]bool{
	StateSleep: true, StateIdle: true, StateThinking: true, StateWorking: true,
	StateAttention: true, StateCompleted: true, StateLimited: true,
	StateError: true, StateOffline: true,
}

func ValidState(state ActivityState) bool { return validStates[state] }

func StatePriority(state ActivityState) int {
	switch state {
	case StateError:
		return 80
	case StateLimited:
		return 70
	case StateAttention:
		return 60
	case StateWorking:
		return 50
	case StateThinking:
		return 40
	case StateCompleted:
		return 30
	case StateIdle:
		return 20
	case StateSleep:
		return 10
	default:
		return 0
	}
}

type UsageWindow struct {
	Available   bool  `json:"available"`
	UsedPercent int   `json:"used_percent,omitempty"`
	ResetsAt    int64 `json:"resets_at,omitempty"`
}

type Fable struct {
	Available   bool   `json:"available"`
	Mode        string `json:"mode,omitempty"`
	UsedPercent int    `json:"used_percent,omitempty"`
	CapPercent  int    `json:"cap_percent,omitempty"`
}

type BankedResets struct {
	Available bool `json:"available"`
	Count     int  `json:"count,omitempty"`
}

type Provider struct {
	Health       Health        `json:"health"`
	Status       ActivityState `json:"status"`
	StatusDetail string        `json:"status_detail,omitempty"`
	UpdatedAt    int64         `json:"updated_at,omitempty"`
	LastError    string        `json:"last_error,omitempty"`
	Model        string        `json:"model,omitempty"`
	LimitName    string        `json:"limit_name,omitempty"`
	Session      UsageWindow   `json:"session"`
	Weekly       UsageWindow   `json:"weekly"`
	Fable        Fable         `json:"fable,omitempty"`
	BankedResets BankedResets  `json:"banked_resets,omitempty"`
}

type Dashboard struct {
	Schema                int                 `json:"schema"`
	GeneratedAt           int64               `json:"generated_at"`
	TimezoneOffsetSeconds int                 `json:"timezone_offset_seconds,omitempty"`
	Providers             map[string]Provider `json:"providers"`
}

func UnavailableProvider() Provider {
	return Provider{
		Health:  HealthUnavailable,
		Status:  StateOffline,
		Session: UsageWindow{},
		Weekly:  UsageWindow{},
	}
}

func NewDashboard(now time.Time) Dashboard {
	_, offset := now.Zone()
	return Dashboard{
		Schema:                SchemaVersion,
		GeneratedAt:           now.Unix(),
		TimezoneOffsetSeconds: offset,
		Providers: map[string]Provider{
			"claude": UnavailableProvider(),
			"codex":  UnavailableProvider(),
		},
	}
}

// Package dto defines HTTP request/response transfer objects for API endpoints.
package dto

// PingResponse is returned by GET /ping.
type PingResponse struct {
	Message string `json:"message"`
}

// HealthResponse matches GET /api/health in web/app/api/health/route.ts.
type HealthResponse struct {
	OK       bool   `json:"ok"`
	Version  string `json:"version"`
	BootTime string `json:"boot_time"`
}

// HeartbeatResponse matches GET /api/heartbeat in web/app/api/heartbeat/route.ts.
type HeartbeatResponse struct {
	OK      bool   `json:"ok"`
	Env     string `json:"env"`
	Version string `json:"version"`
	DB      string `json:"db"`
	TS      string `json:"ts"`
}

// RuntimeBanner matches RuntimeBanner in web/types/runtime-config.ts.
type RuntimeBanner struct {
	ID        string            `json:"id"`
	Kind      string            `json:"kind"`
	Text      map[string]string `json:"text"`
	Href      *string           `json:"href,omitempty"`
	ExpiresAt *string           `json:"expiresAt,omitempty"`
}

// RuntimeConfigResponse matches GET /api/config in web/app/api/config/route.ts.
type RuntimeConfigResponse struct {
	Banners          []RuntimeBanner `json:"banners"`
	MapKitConfigured bool            `json:"mapkit_configured"`
}

const (
	BetaReasonOpen            = "open"
	BetaReasonAllowlisted     = "allowlisted"
	BetaReasonUnauthenticated = "unauthenticated"
	BetaReasonNotAllowlisted  = "not_allowlisted"
)

// SessionUser is the authenticated user identity returned by GET /api/session.
type SessionUser struct {
	ID    string  `json:"id"`
	Email *string `json:"email"`
	Name  *string `json:"name"`
	Image *string `json:"image"`
}

// SessionResponse is returned by GET /api/session for thin-SSR session + beta verification.
type SessionResponse struct {
	User        *SessionUser `json:"user"`
	BetaEnabled bool         `json:"beta_enabled"`
	BetaAllowed bool         `json:"beta_allowed"`
	BetaReason  string       `json:"beta_reason"`
}

// SessionDeleteResponse is returned by DELETE /api/session.
type SessionDeleteResponse struct {
	OK bool `json:"ok"`
}

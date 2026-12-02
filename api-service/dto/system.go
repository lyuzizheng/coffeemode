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
	Banners []RuntimeBanner `json:"banners"`
}

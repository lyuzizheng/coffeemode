package dto

// ResolvedCity matches web/lib/onboarding.ts ResolvedCity.
type ResolvedCity struct {
	ID      string      `json:"id"`
	Name    string      `json:"name"`
	NameZh  string      `json:"nameZh"`
	TZ      string      `json:"tz"`
	Center  Coordinates `json:"center"`
	Runtime bool        `json:"runtime"`
}

// OnboardingLocateResponse is the 200 payload for POST /api/onboarding/locate.
type OnboardingLocateResponse struct {
	City       *ResolvedCity `json:"city"`
	InCoverage bool          `json:"inCoverage"`
}

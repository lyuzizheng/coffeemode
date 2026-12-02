package dto

// POI matches web/shared/places/types.ts POI wire contract.
type POI struct {
	PlaceID            string   `json:"place_id"`
	Source             string   `json:"source"`
	Name               string   `json:"name"`
	Lat                float64  `json:"lat"`
	Lng                float64  `json:"lng"`
	Address            *string  `json:"address"`
	Types              []string `json:"types"`
	BusinessStatus     *string  `json:"business_status"`
	HoursJSON          *string  `json:"hours_json"`
	FetchedAt          string   `json:"fetched_at"`
	ExpiresAt          string   `json:"expires_at,omitempty"`
	NotPersistedReason string   `json:"not_persisted_reason,omitempty"`
}

// POISearchHit extends POI with optional haversine distance in km.
type POISearchHit struct {
	POI
	DistanceKm *float64 `json:"distance_km,omitempty"`
}

// POISearchResponse is returned by GET /api/places/search.
type POISearchResponse struct {
	Results []POISearchHit `json:"results"`
}

// PlacePrediction matches one Autocomplete (New) prediction.
type PlacePrediction struct {
	PlaceID        string   `json:"place_id"`
	Source         string   `json:"source"`
	Name           string   `json:"name"`
	Address        *string  `json:"address"`
	Types          []string `json:"types"`
	DistanceMeters *float64 `json:"distance_meters,omitempty"`
}

// AutocompleteResponse is returned by GET /api/places/autocomplete.
type AutocompleteResponse struct {
	Predictions []PlacePrediction `json:"predictions"`
}

// SkippedPOI describes an external POI skipped by poi-service.
type SkippedPOI struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// StoreExternalRequest is the request body for POST /api/places/external.
type StoreExternalRequest struct {
	POIs []POI `json:"pois"`
}

// StoreExternalResponse is returned by POST /api/places/external.
type StoreExternalResponse struct {
	Stored  int          `json:"stored"`
	Skipped []SkippedPOI `json:"skipped,omitempty"`
}

// ResolveMapsURLRequest is the request body for POST /api/places/resolve.
type ResolveMapsURLRequest struct {
	MapsShareURL      string `json:"maps_share_url"`
	TurnstileResponse string `json:"cf-turnstile-response"`
}

// MapKitTokenResponse is returned by GET /api/mapkit-token.
type MapKitTokenResponse struct {
	Token string `json:"token"`
}

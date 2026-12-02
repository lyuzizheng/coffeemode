package dto

import "coffeemode-api/integration/poiservice"

// SearchReferencePoint is the geographic anchor used for distance calculation and POI biasing.
type SearchReferencePoint struct {
	Lat              *float64 `json:"lat"`
	Lng              *float64 `json:"lng"`
	IsFromCityCenter bool     `json:"is_from_city_center"`
	CityID           string   `json:"city_id,omitempty"`
	CityName         string   `json:"city_name,omitempty"`
}

// SearchResultItem is one merged result (own cafe, stored POI, or live prediction).
type SearchResultItem struct {
	ID                string                      `json:"id"`
	Type              string                      `json:"type"`
	Source            string                      `json:"source"`
	Name              string                      `json:"name"`
	Address           *string                     `json:"address"`
	Lat               *float64                    `json:"lat"`
	Lng               *float64                    `json:"lng"`
	DistanceM         *float64                    `json:"distance_m"`
	IsFromCityCenter  bool                        `json:"is_from_city_center"`
	Cafe              *CafeSummary                `json:"cafe,omitempty"`
	POI               *poiservice.POI             `json:"poi,omitempty"`
	Prediction        *poiservice.PlacePrediction `json:"prediction,omitempty"`
	PredictionSession string                      `json:"prediction_session,omitempty"`
}

// SearchResponse is the JSON payload for GET /api/search.
type SearchResponse struct {
	Results        []SearchResultItem   `json:"results"`
	TotalCount     int                  `json:"total_count"`
	IsWeakResults  bool                 `json:"is_weak_results"`
	ReferencePoint SearchReferencePoint `json:"reference_point"`
	Warnings       []string             `json:"warnings,omitempty"`
}

// SearchExecutionResult wraps SearchResponse with response-header metadata.
type SearchExecutionResult struct {
	Response   *SearchResponse
	SearchMode string // "stored_only" | "live"
	CacheState string // "hit" | "miss" | "bypass"
}

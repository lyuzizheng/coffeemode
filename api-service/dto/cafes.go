package dto

import "coffeemode-api/util/hours"

// StoredImageSource identifies where an attached image originated ("cafe" or "checkin").
type StoredImageSource struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// StoredImage matches web/types/images.ts StoredImage (internal, includes uploader `by`).
type StoredImage struct {
	ID        string             `json:"id"`
	Original  string             `json:"original"`
	Card      string             `json:"card"`
	Thumbnail string             `json:"thumbnail"`
	W         int                `json:"w"`
	H         int                `json:"h"`
	By        string             `json:"by,omitempty"`
	At        string             `json:"at"`
	Source    *StoredImageSource `json:"source,omitempty"`
}

// PublicStoredImage strips internal uploader id `by` for public surfaces (spec 0001 DG13).
type PublicStoredImage struct {
	ID        string             `json:"id"`
	Original  string             `json:"original"`
	Card      string             `json:"card"`
	Thumbnail string             `json:"thumbnail"`
	W         int                `json:"w"`
	H         int                `json:"h"`
	At        string             `json:"at"`
	Source    *StoredImageSource `json:"source,omitempty"`
}

// PublicAuthor is the consented public creator attribution (spec 0006).
type PublicAuthor struct {
	Handle      string  `json:"handle"`
	DisplayName string  `json:"display_name"`
	AvatarURL   *string `json:"avatar_url"`
}

// CafeSummary is returned by nearby/list queries (matches web/types/cafes.ts CafeSummary).
type CafeSummary struct {
	ID                  string            `json:"id"`
	Name                string            `json:"name"`
	Lat                 float64           `json:"lat"`
	Lng                 float64           `json:"lng"`
	Address             *string           `json:"address"`
	City                *string           `json:"city"`
	TZ                  *string           `json:"tz"`
	OpeningHours        hours.WeeklyHours `json:"opening_hours"`
	PriceRange          *int              `json:"price_range"`
	WorkStats           WorkStats         `json:"work_stats"`
	Cover               *string           `json:"cover"`
	DistanceM           *float64          `json:"distance_m,omitempty"`
	MaintainedByService bool              `json:"maintained_by_service"`
	Visibility          string            `json:"visibility,omitempty"`
}

// PublicCafeDetail is the public detail projection for GET /api/cafes/:id (matches web/types/cafes.ts).
type PublicCafeDetail struct {
	ID                  string              `json:"id"`
	Name                string              `json:"name"`
	Lat                 float64             `json:"lat"`
	Lng                 float64             `json:"lng"`
	Address             *string             `json:"address"`
	City                *string             `json:"city"`
	TZ                  *string             `json:"tz"`
	OpeningHours        hours.WeeklyHours   `json:"opening_hours"`
	PriceRange          *int                `json:"price_range"`
	WorkStats           WorkStats           `json:"work_stats"`
	Cover               *string             `json:"cover"`
	MaintainedByService bool                `json:"maintained_by_service"`
	Visibility          string              `json:"visibility,omitempty"`
	Description         *string             `json:"description"`
	Gallery             []PublicStoredImage `json:"gallery"`
	GooglePlaceID       *string             `json:"google_place_id"`
	ApplePOIID          *string             `json:"apple_poi_id"`
	Source              string              `json:"source"`
	CreatedAt           string              `json:"created_at"`
	UpdatedAt           string              `json:"updated_at"`
	OwnedByViewer       bool                `json:"owned_by_viewer"`
	Author              *PublicAuthor       `json:"author"`
}

// ListCafesResponse is the payload for GET /api/cafes and GET /api/cafes/:id/recovery.
type ListCafesResponse struct {
	Cafes []CafeSummary `json:"cafes"`
}

// CreateCafeResponse is the 201 payload for POST /api/cafes.
type CreateCafeResponse struct {
	CafeID    string `json:"cafe_id"`
	CheckinID string `json:"checkin_id"`
	TZ        string `json:"tz"`
}

// DeleteCafeResponse is the 200 payload for DELETE /api/cafes/:id.
type DeleteCafeResponse struct {
	OK               bool   `json:"ok"`
	ID               string `json:"id"`
	RemovedCheckins  int    `json:"removed_checkins"`
	OwnerTransferred bool   `json:"owner_transferred"`
	Shell            bool   `json:"shell"`
}

// SetCafeVisibilityResponse is the 200 payload for PATCH /api/cafes/:id/visibility.
type SetCafeVisibilityResponse struct {
	OK         bool   `json:"ok"`
	ID         string `json:"id"`
	Visibility string `json:"visibility"`
}

// CafeSitemapEntry represents one public live cafe entry for sitemap generation.
type CafeSitemapEntry struct {
	ID        string `json:"id"`
	UpdatedAt string `json:"updated_at"`
	Lastmod   string `json:"lastmod"`
}

// CafeSitemapResponse is the payload for GET /api/cafes/sitemap.
type CafeSitemapResponse struct {
	Entries []CafeSitemapEntry `json:"entries"`
}

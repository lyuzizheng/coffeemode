// Package cafes implements CoffeeMode's Cafes domain: nearby PostGIS listing,
// fused cafe + first check-in creation, detail projection, creator-only deletion/transfer,
// visibility toggle, tombstone recovery, and sitemap export.
package cafes

import (
	"strings"
	"time"

	"coffeemode-api/config"
	dalcafes "coffeemode-api/dal/cafes"
	"coffeemode-api/dto"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util"
	"coffeemode-api/util/cities"
	"coffeemode-api/util/geo"
	"coffeemode-api/util/hours"
	"coffeemode-api/util/validation"
)

const (
	// DefaultServiceAccountID is the fixed CafeMood service account UUID (DG107).
	DefaultServiceAccountID = "00000000-0000-4000-a000-000000000001"
	launchCityTZRadiusKm    = 150.0
)

// GetServiceAccountID resolves SERVICE_ACCOUNT_ID from config with the fixed UUID fallback.
func GetServiceAccountID() string {
	if config.AppConfig != nil {
		id := strings.TrimSpace(config.AppConfig.ServiceAccountID)
		if validation.IsValidUUID(id) {
			return id
		}
	}
	return DefaultServiceAccountID
}

// IsServiceMaintained reports whether createdBy belongs to the service account (or is nil).
func IsServiceMaintained(createdBy *string) bool {
	svcID := GetServiceAccountID()
	if createdBy == nil || *createdBy == "" {
		return true
	}
	return *createdBy == svcID
}

// ResolveCafeTimezone resolves an IANA timezone for (lat, lng, city) with "UTC" fallback.
func ResolveCafeTimezone(lat, lng float64, city *string) string {
	if validation.IsValidLatLng(lat, lng) {
		bestDist := launchCityTZRadiusKm
		bestTZ := ""
		for _, c := range cities.Launch {
			d := geo.HaversineKm(lat, lng, c.Lat, c.Lng)
			if d <= bestDist {
				bestDist = d
				bestTZ = c.TZ
			}
		}
		if bestTZ != "" {
			return bestTZ
		}
	}
	if city != nil {
		if tz := findCityTimezone(*city); tz != "" {
			return tz
		}
	}
	return "UTC"
}

func findCityTimezone(raw string) string {
	if c, ok := cities.Find(raw); ok {
		return c.TZ
	}
	return ""
}

// ToCafeSummary projects a nearby DB row into the public CafeSummary DTO (stripping created_by).
func ToCafeSummary(row dalcafes.NearbyCafeRow) dto.CafeSummary {
	dist := row.DistanceM
	return dto.CafeSummary{
		ID:                  row.ID,
		Name:                row.Name,
		Lat:                 row.Lat,
		Lng:                 row.Lng,
		Address:             row.Address,
		City:                row.City,
		TZ:                  row.TZ,
		OpeningHours:        decodeWeeklyHours(row.OpeningHours),
		PriceRange:          row.PriceRange,
		WorkStats:           servicestats.CoerceWorkStats(row.WorkStats, servicestats.DimWeightsFromConfig()),
		Cover:               row.Cover,
		DistanceM:           &dist,
		MaintainedByService: IsServiceMaintained(row.CreatedBy),
		Visibility:          row.Visibility,
	}
}

// ToPublicCafeDetail projects a cafe detail row into PublicCafeDetail (spec 0001 DG13, spec 0006).
func ToPublicCafeDetail(row *dalcafes.CafeDetailRow, viewerID string) *dto.PublicCafeDetail {
	serviceMaintained := IsServiceMaintained(row.CreatedBy)
	ownedByViewer := viewerID != "" && row.CreatedBy != nil && *row.CreatedBy == viewerID

	var author *dto.PublicAuthor
	if !serviceMaintained && row.AuthorHandle != nil && *row.AuthorHandle != "" &&
		row.AuthorDisplayName != nil && *row.AuthorDisplayName != "" {
		author = &dto.PublicAuthor{
			Handle:      *row.AuthorHandle,
			DisplayName: *row.AuthorDisplayName,
			AvatarURL:   row.AuthorAvatarURL,
		}
	}

	return &dto.PublicCafeDetail{
		ID:                  row.ID,
		Name:                row.Name,
		Lat:                 row.Lat,
		Lng:                 row.Lng,
		Address:             row.Address,
		City:                row.City,
		TZ:                  row.TZ,
		OpeningHours:        decodeWeeklyHours(row.OpeningHours),
		PriceRange:          row.PriceRange,
		WorkStats:           servicestats.CoerceWorkStats(row.WorkStats, servicestats.DimWeightsFromConfig()),
		Cover:               row.Cover,
		MaintainedByService: serviceMaintained,
		Visibility:          row.Visibility,
		Description:         row.Description,
		Gallery:             decodePublicGallery(row.Gallery),
		GooglePlaceID:       row.GooglePlaceID,
		ApplePOIID:          row.ApplePOIID,
		Source:              row.Source,
		CreatedAt:           row.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:           row.UpdatedAt.UTC().Format(time.RFC3339Nano),
		OwnedByViewer:       ownedByViewer,
		Author:              author,
	}
}

func decodeWeeklyHours(raw []byte) hours.WeeklyHours {
	if len(raw) == 0 {
		return nil
	}
	var wh hours.WeeklyHours
	if err := util.Unmarshal(raw, &wh); err != nil {
		return nil
	}
	return wh
}

func decodePublicGallery(raw []byte) []dto.PublicStoredImage {
	if len(raw) == 0 {
		return []dto.PublicStoredImage{}
	}
	var stored []dto.StoredImage
	if err := util.Unmarshal(raw, &stored); err != nil || len(stored) == 0 {
		return []dto.PublicStoredImage{}
	}
	out := make([]dto.PublicStoredImage, 0, len(stored))
	for _, img := range stored {
		out = append(out, dto.PublicStoredImage{
			ID:        img.ID,
			Original:  img.Original,
			Card:      img.Card,
			Thumbnail: img.Thumbnail,
			W:         img.W,
			H:         img.H,
			At:        img.At,
			Source:    img.Source,
		})
	}
	return out
}

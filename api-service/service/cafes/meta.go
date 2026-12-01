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
	"coffeemode-api/util/geo"
	"coffeemode-api/util/hours"
	"coffeemode-api/util/validation"
)

const (
	// DefaultServiceAccountID is the fixed CafeMood service account UUID (DG107).
	DefaultServiceAccountID = "00000000-0000-4000-a000-000000000001"
	launchCityTZRadiusKm    = 150.0
)

type launchCity struct {
	id     string
	name   string
	nameZh string
	code   string
	lat    float64
	lng    float64
	tz     string
}

var launchCities = []launchCity{
	{id: "singapore", name: "Singapore", nameZh: "新加坡", code: "SG/SIN", lat: 1.3521, lng: 103.8198, tz: "Asia/Singapore"},
	{id: "tokyo", name: "Tokyo", nameZh: "东京", code: "JP/TYO", lat: 35.6762, lng: 139.6503, tz: "Asia/Tokyo"},
	{id: "seoul", name: "Seoul", nameZh: "首尔", code: "KR/SEL", lat: 37.5665, lng: 126.978, tz: "Asia/Seoul"},
	{id: "taipei", name: "Taipei", nameZh: "台北", code: "TW/TPE", lat: 25.033, lng: 121.5654, tz: "Asia/Taipei"},
	{id: "shanghai", name: "Shanghai", nameZh: "上海", code: "CN/SHA", lat: 31.2304, lng: 121.4737, tz: "Asia/Shanghai"},
	{id: "bangkok", name: "Bangkok", nameZh: "曼谷", code: "TH/BKK", lat: 13.7563, lng: 100.5018, tz: "Asia/Bangkok"},
	{id: "hongkong", name: "Hong Kong", nameZh: "香港", code: "HK/HKG", lat: 22.3193, lng: 114.1694, tz: "Asia/Hong_Kong"},
	{id: "melbourne", name: "Melbourne", nameZh: "墨尔本", code: "AU/MEL", lat: -37.8136, lng: 144.9631, tz: "Australia/Melbourne"},
	{id: "berlin", name: "Berlin", nameZh: "柏林", code: "DE/BER", lat: 52.52, lng: 13.405, tz: "Europe/Berlin"},
	{id: "london", name: "London", nameZh: "伦敦", code: "GB/LON", lat: 51.5074, lng: -0.1278, tz: "Europe/London"},
}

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
		for _, c := range launchCities {
			d := geo.HaversineKm(lat, lng, c.lat, c.lng)
			if d <= bestDist {
				bestDist = d
				bestTZ = c.tz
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
	norm := normalizeCityKey(raw)
	if norm == "" {
		return ""
	}
	for _, c := range launchCities {
		if normalizeCityKey(c.id) == norm ||
			normalizeCityKey(c.code) == norm ||
			normalizeCityKey(c.name) == norm ||
			normalizeCityKey(c.nameZh) == norm {
			return c.tz
		}
	}
	return ""
}

func normalizeCityKey(s string) string {
	r := strings.NewReplacer(" ", "", "-", "", "_", "", "/", "")
	return r.Replace(strings.ToLower(strings.TrimSpace(s)))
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

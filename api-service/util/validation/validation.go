// Package validation provides shared input validators (UUID, coordinates, Maps URL allowlist).
package validation

import (
	"math"
	"net/url"
	"regexp"
	"strings"
	"unicode"

	"github.com/google/uuid"
)

const (
	minLat = -90.0
	maxLat = 90.0
	minLng = -180.0
	maxLng = 180.0
)

var (
	exactMapsHosts = map[string]struct{}{
		"goo.gl":          {},
		"maps.app.goo.gl": {},
		"maps.apple":      {},
		"maps.apple.com":  {},
	}

	googleMapsHostRe = regexp.MustCompile(
		`^(?:www\.|maps\.)?google\.(?:com|[a-z]{2}|(?:com|co|org|net|ac|gov|edu)\.[a-z]{2})$`,
	)
)

// IsValidUUID reports whether raw is a valid canonical UUID string.
func IsValidUUID(raw string) bool {
	if len(raw) != 36 {
		return false
	}
	_, err := uuid.Parse(raw)
	return err == nil
}

// IsValidLat reports whether lat is a finite latitude in [-90, 90].
func IsValidLat(lat float64) bool {
	return !math.IsNaN(lat) && !math.IsInf(lat, 0) && lat >= minLat && lat <= maxLat
}

// IsValidLng reports whether lng is a finite longitude in [-180, 180].
func IsValidLng(lng float64) bool {
	return !math.IsNaN(lng) && !math.IsInf(lng, 0) && lng >= minLng && lng <= maxLng
}

// IsValidLatLng reports whether (lat, lng) is a valid WGS-84 coordinate pair.
func IsValidLatLng(lat, lng float64) bool {
	return IsValidLat(lat) && IsValidLng(lng)
}

// IsMapsHost reports whether hostname is an allowlisted Google Maps or Apple Maps host
// (case-insensitive), matching web/shared/places/maps-hosts.ts 1:1.
func IsMapsHost(hostname string) bool {
	h := strings.ToLower(strings.TrimSpace(hostname))
	if _, ok := exactMapsHosts[h]; ok {
		return true
	}
	return googleMapsHostRe.MatchString(h)
}

// IsValidMapsURL reports whether raw is a valid HTTPS URL whose hostname is in
// CoffeeMode's Maps share-link allowlist (matching web/lib/places/validate-maps-url.ts).
func IsValidMapsURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u == nil {
		return false
	}
	if !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	host := u.Hostname()
	if host == "" {
		return false
	}
	return IsMapsHost(host)
}

// HasControlChars reports whether s contains any Unicode C0/C1 control character
// (\p{Cc}: U+0000-U+001F, U+007F-U+009F), matching web/lib/validation/common.ts.
func HasControlChars(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Cc, r) {
			return true
		}
	}
	return false
}

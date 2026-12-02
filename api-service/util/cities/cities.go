// Package cities holds the launch-city table (DG50) shared by cafes, search and
// onboarding. It mirrors web/lib/cities.ts 1:1.
package cities

import (
	"strings"

	"coffeemode-api/util/geo"
)

// City describes one launch city.
type City struct {
	ID     string
	Name   string
	NameZh string
	Code   string
	Lat    float64
	Lng    float64
	TZ     string
}

// Launch is the ordered launch-city list; Launch[0] is the default city.
var Launch = []City{
	{ID: "singapore", Name: "Singapore", NameZh: "新加坡", Code: "SG/SIN", Lat: 1.3521, Lng: 103.8198, TZ: "Asia/Singapore"},
	{ID: "tokyo", Name: "Tokyo", NameZh: "东京", Code: "JP/TYO", Lat: 35.6762, Lng: 139.6503, TZ: "Asia/Tokyo"},
	{ID: "seoul", Name: "Seoul", NameZh: "首尔", Code: "KR/SEL", Lat: 37.5665, Lng: 126.978, TZ: "Asia/Seoul"},
	{ID: "taipei", Name: "Taipei", NameZh: "台北", Code: "TW/TPE", Lat: 25.033, Lng: 121.5654, TZ: "Asia/Taipei"},
	{ID: "shanghai", Name: "Shanghai", NameZh: "上海", Code: "CN/SHA", Lat: 31.2304, Lng: 121.4737, TZ: "Asia/Shanghai"},
	{ID: "bangkok", Name: "Bangkok", NameZh: "曼谷", Code: "TH/BKK", Lat: 13.7563, Lng: 100.5018, TZ: "Asia/Bangkok"},
	{ID: "hongkong", Name: "Hong Kong", NameZh: "香港", Code: "HK/HKG", Lat: 22.3193, Lng: 114.1694, TZ: "Asia/Hong_Kong"},
	{ID: "melbourne", Name: "Melbourne", NameZh: "墨尔本", Code: "AU/MEL", Lat: -37.8136, Lng: 144.9631, TZ: "Australia/Melbourne"},
	{ID: "berlin", Name: "Berlin", NameZh: "柏林", Code: "DE/BER", Lat: 52.52, Lng: 13.405, TZ: "Europe/Berlin"},
	{ID: "london", Name: "London", NameZh: "伦敦", Code: "GB/LON", Lat: 51.5074, Lng: -0.1278, TZ: "Europe/London"},
}

// Default returns the default city (Singapore).
func Default() City { return Launch[0] }

func normalizeKey(s string) string {
	r := strings.NewReplacer(" ", "", "-", "", "_", "", "/", "")
	return r.Replace(strings.ToLower(strings.TrimSpace(s)))
}

// Find looks a city up by id, code, name or Chinese name.
func Find(query string) (City, bool) {
	norm := normalizeKey(query)
	if norm == "" {
		return City{}, false
	}
	for _, c := range Launch {
		if normalizeKey(c.ID) == norm || normalizeKey(c.Code) == norm ||
			normalizeKey(c.Name) == norm || normalizeKey(c.NameZh) == norm {
			return c, true
		}
	}
	return City{}, false
}

// FindByCountry looks a city up by ISO 3166-1 alpha-2 country code.
func FindByCountry(code string) (City, bool) {
	norm := strings.ToUpper(strings.TrimSpace(code))
	if norm == "" {
		return City{}, false
	}
	for _, c := range Launch {
		if strings.ToUpper(strings.SplitN(c.Code, "/", 2)[0]) == norm {
			return c, true
		}
	}
	return City{}, false
}

// Nearest returns the launch city within coverageKm of (lat,lng); ties go to the later entry (web parity).
func Nearest(lat, lng, coverageKm float64) (City, bool) {
	var best City
	found := false
	bestKm := coverageKm
	for _, c := range Launch {
		km := geo.HaversineKm(lat, lng, c.Lat, c.Lng)
		if km <= bestKm {
			best, found, bestKm = c, true, km
		}
	}
	return best, found
}

// DetectIPCity resolves a launch city from Cloudflare IP geolocation headers
// (cf-ipcity -> cf-ipcountry), matching web/lib/cities.ts detectIpCity.
func DetectIPCity(cfCity, cfCountry string) (City, bool) {
	if trimmed := strings.TrimSpace(cfCity); trimmed != "" {
		if c, ok := Find(trimmed); ok {
			return c, true
		}
	}
	if trimmed := strings.TrimSpace(cfCountry); trimmed != "" {
		if c, ok := FindByCountry(trimmed); ok {
			return c, true
		}
	}
	return City{}, false
}

// ResolveEffectiveCity returns the canonical city ID from explicitCity, falling
// back to Cloudflare headers and finally Default().ID (matching web/lib/cities.ts).
func ResolveEffectiveCity(cfCity, cfCountry, explicitCity string) string {
	if trimmed := strings.TrimSpace(explicitCity); trimmed != "" {
		if c, ok := Find(trimmed); ok {
			return c.ID
		}
	}
	if c, ok := DetectIPCity(cfCity, cfCountry); ok {
		return c.ID
	}
	return Default().ID
}

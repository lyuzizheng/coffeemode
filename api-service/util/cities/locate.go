package cities

import "strings"

// Coordinates represents a WGS-84 lat/lng pair.
type Coordinates struct {
	Lat float64
	Lng float64
}

// ResolvedCity describes either a launch city or an rt-<zone> runtime city (DG121, BRAWUKA-695).
type ResolvedCity struct {
	ID      string
	Name    string
	NameZh  string
	TZ      string
	Center  Coordinates
	Runtime bool
}

// LocateResolution is the result of ResolveLocatedCity.
type LocateResolution struct {
	City       *ResolvedCity
	InCoverage bool
}

// ResolveLocatedCity maps (lat, lng) to the nearest launch city inside coverageKm,
// or to an rt-<zone> runtime city derived from offline IANA timezone boundaries.
// Ocean/Etc/UTC coordinates return { City: nil, InCoverage: false }.
func ResolveLocatedCity(lat, lng, coverageKm float64) LocateResolution {
	if nearest, ok := Nearest(lat, lng, coverageKm); ok {
		return LocateResolution{
			InCoverage: true,
			City: &ResolvedCity{
				ID:      nearest.ID,
				Name:    nearest.Name,
				NameZh:  nearest.NameZh,
				TZ:      nearest.TZ,
				Center:  Coordinates{Lat: nearest.Lat, Lng: nearest.Lng},
				Runtime: false,
			},
		}
	}

	tz := LookupTimezone(lat, lng)
	if tz == "" || strings.HasPrefix(tz, "Etc/") || tz == "UTC" {
		return LocateResolution{InCoverage: false, City: nil}
	}
	countryCode := CountryCodeForTimezone(tz)
	if countryCode == "" {
		return LocateResolution{InCoverage: false, City: nil}
	}
	name := LocalizedCountryName(countryCode, "en")
	if name == "" {
		name = countryCode
	}
	nameZh := LocalizedCountryName(countryCode, "zh")
	if nameZh == "" {
		nameZh = name
	}
	return LocateResolution{
		InCoverage: false,
		City: &ResolvedCity{
			ID:      RuntimeCityID(tz),
			Name:    name,
			NameZh:  nameZh,
			TZ:      tz,
			Center:  Coordinates{Lat: lat, Lng: lng},
			Runtime: true,
		},
	}
}

package search

import (
	"math"
	"strconv"
	"strings"

	"coffeemode-api/common/errs"
	"coffeemode-api/util/cities"
	"coffeemode-api/util/validation"
)

// ParsedQuery holds the permissively parsed filters and raw strings for exact validation parity.
type ParsedQuery struct {
	Filters       Filters
	RawLat        string
	RawLng        string
	RawLimit      string
	RawLimitFloat *float64
}

// ParseQuery parses GET /api/search query parameters matching web/lib/search/search-params.ts.
func ParseQuery(get func(name string) string) ParsedQuery {
	q := strings.TrimSpace(get("q"))
	city := strings.TrimSpace(get("city"))
	rawLat := get("lat")
	rawLng := get("lng")
	rawLimit := get("limit")

	lat := parseQueryFloat(rawLat)
	lng := parseQueryFloat(rawLng)
	limitFloat := parseQueryFloat(rawLimit)
	var limitInt *int
	if limitFloat != nil && math.Trunc(*limitFloat) == *limitFloat {
		v := int(*limitFloat)
		limitInt = &v
	}

	rawRanking := strings.TrimSpace(get("ranking"))
	ranking := ""
	if rawRanking == "good_first" || rawRanking == "relevance" {
		ranking = rawRanking
	}

	var maxStay *string
	if ms := strings.TrimSpace(get("filter_max_stay")); ms != "" && IsValidMaxStay(ms) {
		maxStay = &ms
	}

	f := Filters{
		Q:             q,
		City:          city,
		Lat:           lat,
		Lng:           lng,
		OpenNow:       parseQueryBool(get("open_now")),
		IncludeLive:   parseQueryBool(get("include_live")),
		FilterWifi:    parseQueryScore(get("filter_wifi")),
		FilterOutlets: parseQueryScore(get("filter_outlets")),
		FilterSeats:   parseQueryScore(get("filter_seats")),
		FilterTemp:    parseQueryScore(get("filter_temp")),
		FilterCoffee:  parseQueryScore(get("filter_coffee")),
		FilterOverall: parseQueryScore(get("filter_overall")),
		FilterMaxStay: maxStay,
		Limit:         limitInt,
		Ranking:       ranking,
	}

	return ParsedQuery{
		Filters:       f,
		RawLat:        rawLat,
		RawLng:        rawLng,
		RawLimit:      rawLimit,
		RawLimitFloat: limitFloat,
	}
}

// ValidateQuery enforces GET /api/search validation in the exact web check order:
// q control chars -> lat -> lng -> lat/lng pairing -> limit -> known city.
func ValidateQuery(p ParsedQuery) (Filters, error) {
	f := p.Filters
	if f.Q != "" && validation.HasControlChars(f.Q) {
		return Filters{}, errs.New(errs.CodeInvalidRequest, "q must not contain control characters")
	}
	if err := validateCoordinates(p); err != nil {
		return Filters{}, err
	}
	if err := validateLimit(p); err != nil {
		return Filters{}, err
	}
	if f.City != "" {
		if _, ok := cities.Find(f.City); !ok {
			return Filters{}, errs.New(errs.CodeInvalidRequest, "unknown city")
		}
	}
	return f, nil
}

func validateCoordinates(p ParsedQuery) error {
	latPresent := strings.TrimSpace(p.RawLat) != ""
	lngPresent := strings.TrimSpace(p.RawLng) != ""
	if (latPresent && p.Filters.Lat == nil) || (p.Filters.Lat != nil && (*p.Filters.Lat < -90 || *p.Filters.Lat > 90)) {
		return errs.New(errs.CodeInvalidRequest, "lat must be a number within [-90, 90]")
	}
	if (lngPresent && p.Filters.Lng == nil) || (p.Filters.Lng != nil && (*p.Filters.Lng < -180 || *p.Filters.Lng > 180)) {
		return errs.New(errs.CodeInvalidRequest, "lng must be a number within [-180, 180]")
	}
	if latPresent != lngPresent {
		return errs.New(errs.CodeInvalidRequest, "lat and lng must be provided together")
	}
	return nil
}

func validateLimit(p ParsedQuery) error {
	if strings.TrimSpace(p.RawLimit) == "" {
		return nil
	}
	if p.RawLimitFloat == nil || math.Trunc(*p.RawLimitFloat) != *p.RawLimitFloat || *p.RawLimitFloat <= 0 {
		return errs.New(errs.CodeInvalidRequest, "limit must be a positive integer")
	}
	return nil
}

func parseQueryFloat(raw string) *float64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	v, err := strconv.ParseFloat(trimmed, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	return &v
}

func parseQueryBool(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "1", "true":
		return true
	default:
		return false
	}
}

func parseQueryScore(raw string) *int {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	v, err := strconv.Atoi(trimmed)
	if err != nil || v < 0 || v > 100 {
		return nil
	}
	return &v
}

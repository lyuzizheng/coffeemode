package search

import (
	"math"
	"slices"
	"sort"
	"strings"

	"coffeemode-api/config"
	"coffeemode-api/dto"
	"coffeemode-api/util/cities"
)

func truncateAndSort(items []dto.SearchResultItem, filters Filters) []dto.SearchResultItem {
	filtered := applyMinRelevanceTruncation(items, filters.Q)
	effectiveRanking := filters.Ranking
	if effectiveRanking == "" {
		effectiveRanking = config.ProductConfig.Search.RankingMode
	}
	isGoodFirst := effectiveRanking == "good_first"

	sort.SliceStable(filtered, func(i, j int) bool {
		return compareSearchItems(filtered[i], filtered[j], filters.Q, isGoodFirst)
	})
	return filtered
}

func applyMinRelevanceTruncation(items []dto.SearchResultItem, q string) []dto.SearchResultItem {
	if strings.TrimSpace(q) == "" {
		return items
	}
	minScore := config.ProductConfig.Search.MinRelevanceScore
	hasHigh := false
	for _, it := range items {
		if scoreRelevance(it.Name, q) >= minScore {
			hasHigh = true
			break
		}
	}
	if !hasHigh {
		return items
	}
	kept := make([]dto.SearchResultItem, 0, len(items))
	for _, it := range items {
		if scoreRelevance(it.Name, q) >= minScore {
			kept = append(kept, it)
		}
	}
	return kept
}

func compareSearchItems(a, b dto.SearchResultItem, q string, isGoodFirst bool) bool {
	relA := scoreRelevance(a.Name, q) + goodFirstBoost(isGoodFirst, a.Cafe)
	relB := scoreRelevance(b.Name, q) + goodFirstBoost(isGoodFirst, b.Cafe)
	if relA != relB {
		return relA > relB
	}
	if cmp := compareDistance(a.DistanceM, b.DistanceM); cmp != 0 {
		return cmp < 0
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.ID < b.ID
}

func compareDistance(a, b *float64) int {
	if a != nil && b != nil {
		if *a < *b {
			return -1
		}
		if *a > *b {
			return 1
		}
		return 0
	}
	if a != nil {
		return -1
	}
	if b != nil {
		return 1
	}
	return 0
}

// ResolveReferencePoint computes the geographic anchor from explicit lat/lng, city, or default city.
func ResolveReferencePoint(lat, lng *float64, cityQuery string) dto.SearchReferencePoint {
	if lat != nil && lng != nil && !math.IsNaN(*lat) && !math.IsInf(*lat, 0) &&
		!math.IsNaN(*lng) && !math.IsInf(*lng, 0) {
		la, lo := *lat, *lng
		return dto.SearchReferencePoint{
			Lat:              &la,
			Lng:              &lo,
			IsFromCityCenter: false,
		}
	}
	if cityQuery != "" {
		if c, ok := cities.Find(cityQuery); ok {
			la, lo := c.Lat, c.Lng
			return dto.SearchReferencePoint{
				Lat:              &la,
				Lng:              &lo,
				IsFromCityCenter: true,
				CityID:           c.ID,
				CityName:         c.Name,
			}
		}
		return dto.SearchReferencePoint{Lat: nil, Lng: nil, IsFromCityCenter: false}
	}
	def := cities.Default()
	la, lo := def.Lat, def.Lng
	return dto.SearchReferencePoint{
		Lat:              &la,
		Lng:              &lo,
		IsFromCityCenter: true,
		CityID:           def.ID,
		CityName:         def.Name,
	}
}

func resolvePOIQuery(filters Filters) string {
	if HasWorkFiltersActive(filters) {
		return ""
	}
	trimmed := strings.TrimSpace(filters.Q)
	if len([]rune(trimmed)) < config.ProductConfig.Search.MinPoiQueryLength {
		return ""
	}
	return trimmed
}

func scoreRelevance(name, q string) int {
	trimmed := strings.ToLower(strings.TrimSpace(q))
	if trimmed == "" {
		return 0
	}
	lowerName := strings.ToLower(name)
	w := config.ProductConfig.Search.RelevanceWeights
	if lowerName == trimmed {
		return w.ExactNameMatch
	}
	if strings.HasPrefix(lowerName, trimmed) {
		return w.PrefixMatch
	}
	if strings.Contains(lowerName, trimmed) {
		return w.FuzzyMatch
	}
	return w.SecondaryMatch
}

func goodFirstBoost(enabled bool, cafe *dto.CafeSummary) int {
	if !enabled || cafe == nil {
		return 0
	}
	gf := config.ProductConfig.Search.GoodFirst
	ws := cafe.WorkStats
	if (ws.ExperienceScore != nil && *ws.ExperienceScore >= float64(gf.ExperienceMin)) ||
		(ws.CompositeScore != nil && *ws.CompositeScore >= float64(gf.CompositeMin)) {
		return gf.Boost
	}
	return 0
}

func resolveSuggestionLimit(reqLimit *int) int {
	def := config.ProductConfig.Search.DefaultSuggestionLimit
	maxLim := config.ProductConfig.Search.MaxSuggestionLimit
	limit := def
	if reqLimit != nil {
		limit = *reqLimit
	}
	if limit > maxLim {
		limit = maxLim
	}
	if limit < 0 {
		limit = 0
	}
	return limit
}

func isPOIDegraded(warnings []string) bool {
	return slices.Contains(warnings, "poi_unavailable") || slices.Contains(warnings, "live_poi_unavailable")
}

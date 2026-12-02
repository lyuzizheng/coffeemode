package search

import (
	"time"

	"coffeemode-api/dto"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util/hours"
)

// Filters holds the parsed and normalized parameters for a unified search execution.
type Filters struct {
	Q             string
	City          string
	Lat           *float64
	Lng           *float64
	OpenNow       bool
	IncludeLive   bool
	FilterWifi    *int
	FilterOutlets *int
	FilterSeats   *int
	FilterTemp    *int
	FilterCoffee  *int
	FilterOverall *int
	FilterMaxStay *string
	Limit         *int
	Ranking       string
	ViewerID      string
}

var maxStayOrder = map[string]int{
	"unknown":   -1,
	"peak":      0,
	"1h":        1,
	"2h":        2,
	"3h":        3,
	"unlimited": 4,
}

var maxStayOrderedKeys = []string{"unknown", "peak", "1h", "2h", "3h", "unlimited"}

// IsValidMaxStay reports whether s is a valid max_stay filter label.
func IsValidMaxStay(s string) bool {
	_, ok := maxStayOrder[s]
	return ok
}

// AcceptableMaxStayLabels returns the max_stay labels that satisfy a user's filter_max_stay.
// Matches web/lib/search/filter.ts acceptableMaxStayLabels 1:1.
func AcceptableMaxStayLabels(maxStay string) []string {
	if maxStay == "peak" {
		return []string{"peak"}
	}
	target, ok := maxStayOrder[maxStay]
	if !ok {
		return nil
	}
	var out []string
	for _, label := range maxStayOrderedKeys {
		if maxStayOrder[label] >= target {
			out = append(out, label)
		}
	}
	return out
}

// MatchesWorkDimension checks whether a cafe's work_stats average for dim meets threshold.
func MatchesWorkDimension(stats dto.WorkStats, dim dto.WorkDim, threshold int) bool {
	avg := servicestats.GetDimensionAverage(stats, dim)
	if avg == nil {
		return false
	}
	return *avg >= float64(threshold)
}

// MatchesMaxStay checks whether a cafe's consensus max_stay satisfies maxStay.
func MatchesMaxStay(stats dto.WorkStats, maxStay string) bool {
	consensus := servicestats.PolicyMaxStayConsensus(stats)
	if consensus == nil {
		return false
	}
	cOrd, ok := maxStayOrder[*consensus]
	if !ok {
		return false
	}
	if maxStay == "peak" {
		return *consensus == "peak"
	}
	tOrd, ok := maxStayOrder[maxStay]
	if !ok {
		return false
	}
	return cOrd >= tOrd
}

// MatchesAllFilters runs the shared in-memory post-check over a cafe summary (matching web/lib/search/filter.ts).
func MatchesAllFilters(cafe dto.CafeSummary, f Filters, instant time.Time) bool {
	checks := []struct {
		threshold *int
		dim       dto.WorkDim
	}{
		{f.FilterWifi, dto.WorkDimWifi},
		{f.FilterOutlets, dto.WorkDimOutlets},
		{f.FilterSeats, dto.WorkDimSeats},
		{f.FilterTemp, dto.WorkDimTemp},
		{f.FilterCoffee, dto.WorkDimCoffee},
		{f.FilterOverall, dto.WorkDimOverall},
	}
	for _, ch := range checks {
		if ch.threshold != nil && !MatchesWorkDimension(cafe.WorkStats, ch.dim, *ch.threshold) {
			return false
		}
	}
	if f.FilterMaxStay != nil && !MatchesMaxStay(cafe.WorkStats, *f.FilterMaxStay) {
		return false
	}
	if f.OpenNow {
		tz := ""
		if cafe.TZ != nil {
			tz = *cafe.TZ
		}
		open := hours.IsOpenAt(cafe.OpeningHours, tz, instant)
		if open == nil || !*open {
			return false
		}
	}
	return true
}

// HasWorkFiltersActive reports whether any work-dimension or max_stay filter is set.
func HasWorkFiltersActive(f Filters) bool {
	return f.FilterWifi != nil ||
		f.FilterOutlets != nil ||
		f.FilterSeats != nil ||
		f.FilterTemp != nil ||
		f.FilterCoffee != nil ||
		f.FilterOverall != nil ||
		f.FilterMaxStay != nil
}

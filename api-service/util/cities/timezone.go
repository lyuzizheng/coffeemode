package cities

import (
	"sync"

	"github.com/ringsaturn/tzf"

	"coffeemode-api/util/validation"
)

var (
	tzFinderOnce sync.Once
	tzFinder     tzf.F
)

func getTZFinder() tzf.F {
	tzFinderOnce.Do(func() {
		f, err := tzf.NewDefaultFinder()
		if err == nil {
			tzFinder = f
		}
	})
	return tzFinder
}

// LookupTimezone resolves the IANA timezone for (lat, lng) using the embedded
// offline timezone boundary index (matching tz-lookup in web). Returns "" if
// coordinates are invalid or lie outside any mapped timezone.
func LookupTimezone(lat, lng float64) string {
	if !validation.IsValidLatLng(lat, lng) {
		return ""
	}
	f := getTZFinder()
	if f == nil {
		return ""
	}
	return f.GetTimezoneName(lng, lat)
}

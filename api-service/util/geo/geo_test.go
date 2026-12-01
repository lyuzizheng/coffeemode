package geo_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"

	"coffeemode-api/util/geo"
)

func TestHaversine(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name               string
		lat1, lng1         float64
		lat2, lng2         float64
		wantKm             float64
		toleranceKm        float64
		wantDistanceMeters int
	}{
		{"same point", 1.3521, 103.8198, 1.3521, 103.8198, 0, 0.0001, 0},
		{"singapore to tokyo", 1.3521, 103.8198, 35.6762, 139.6503, 5312.0, 20.0, -1},
		{"antipodal does not NaN", 0, 0, 0, 180, math.Pi * geo.EarthRadiusKm, 0.01, -1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			km := geo.HaversineKm(tc.lat1, tc.lng1, tc.lat2, tc.lng2)
			assert.False(t, math.IsNaN(km))
			assert.InDelta(t, tc.wantKm, km, tc.toleranceKm)
			if tc.wantDistanceMeters >= 0 {
				assert.Equal(t, tc.wantDistanceMeters, geo.HaversineDistanceM(tc.lat1, tc.lng1, tc.lat2, tc.lng2))
			}
		})
	}
}

func TestWrapLngAndDegrees(t *testing.T) {
	t.Parallel()

	assert.InDelta(t, 111.32, geo.KmPerDegLat(), 0.001)
	assert.InDelta(t, 111.32, geo.KmPerDegLng(0), 0.001)
	assert.Greater(t, geo.KmPerDegLng(89.99999), 0.0)

	assert.InDelta(t, -179.0, geo.WrapLng(181.0), 0.0001)
	assert.InDelta(t, 179.0, geo.WrapLng(-181.0), 0.0001)
	assert.InDelta(t, -180.0, geo.WrapLng(180.0), 0.0001)
}

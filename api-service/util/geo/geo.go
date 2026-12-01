// Package geo provides great-circle (haversine) distance and bounding-box helpers
// matching web/shared/places/geo.ts 1:1.
package geo

import "math"

const (
	// EarthRadiusKm is the mean Earth radius in kilometers (IUGG).
	EarthRadiusKm = 6371.0088
	// EarthRadiusM is the mean Earth radius in meters.
	EarthRadiusM = EarthRadiusKm * 1000.0
	// kmPerDegreeLat is approximate kilometers per degree of latitude.
	kmPerDegreeLat = 111.32
	degToRad       = math.Pi / 180.0
)

// HaversineKm returns the great-circle distance in kilometers between two WGS-84 points.
func HaversineKm(lat1, lng1, lat2, lng2 float64) float64 {
	dLat := (lat2 - lat1) * degToRad
	dLng := (lng2 - lng1) * degToRad
	sinLat := math.Sin(dLat / 2)
	sinLng := math.Sin(dLng / 2)
	a := sinLat*sinLat + math.Cos(lat1*degToRad)*math.Cos(lat2*degToRad)*sinLng*sinLng
	if a > 1 {
		a = 1
	}
	return 2 * EarthRadiusKm * math.Asin(math.Sqrt(a))
}

// HaversineDistanceM returns the great-circle distance in meters rounded to the nearest integer.
func HaversineDistanceM(lat1, lng1, lat2, lng2 float64) int {
	return int(math.Round(HaversineKm(lat1, lng1, lat2, lng2) * 1000.0))
}

// KmPerDegLat returns approximate kilometers per degree of latitude.
func KmPerDegLat() float64 {
	return kmPerDegreeLat
}

// KmPerDegLng returns approximate kilometers per degree of longitude at lat.
func KmPerDegLng(lat float64) float64 {
	clamped := math.Max(-89.9999, math.Min(89.9999, lat))
	return kmPerDegreeLat * math.Cos(clamped*degToRad)
}

// WrapLng normalizes a longitude into [-180, 180).
func WrapLng(lng float64) float64 {
	return math.Mod(math.Mod(lng+180.0, 360.0)+360.0, 360.0) - 180.0
}

package validation_test

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"

	"coffeemode-api/util/validation"
)

func TestIsValidUUID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw  string
		want bool
	}{
		{"550e8400-e29b-41d4-a716-446655440000", true},
		{"550E8400-E29B-41D4-A716-446655440000", true},
		{"550e8400e29b41d4a716446655440000", false}, // non-canonical 32-char form rejected
		{"not-a-uuid", false},
		{"", false},
	}

	for _, tc := range cases {
		assert.Equal(t, tc.want, validation.IsValidUUID(tc.raw), tc.raw)
	}
}

func TestIsValidLatLng(t *testing.T) {
	t.Parallel()

	assert.True(t, validation.IsValidLatLng(1.35, 103.8))
	assert.True(t, validation.IsValidLatLng(-90, -180))
	assert.True(t, validation.IsValidLatLng(90, 180))
	assert.False(t, validation.IsValidLatLng(90.001, 0))
	assert.False(t, validation.IsValidLatLng(0, 180.001))
	assert.False(t, validation.IsValidLatLng(math.NaN(), 0))
	assert.False(t, validation.IsValidLatLng(0, math.Inf(1)))
}

func TestIsValidMapsURL(t *testing.T) {
	t.Parallel()

	cases := []struct {
		url  string
		want bool
	}{
		{"https://maps.app.goo.gl/abc123", true},
		{"https://goo.gl/maps/xyz", true},
		{"https://maps.apple.com/?ll=1.35,103.8", true},
		{"https://maps.apple/p/abc", true},
		{"https://www.google.com/maps/place/Coffee", true},
		{"https://maps.google.de/maps?q=cafe", true},
		{"https://www.google.co.uk/maps/place/Test", true},
		{"https://www.google.com.sg/maps/place/Test", true},
		{"http://maps.app.goo.gl/abc123", false},       // http rejected
		{"https://drive.google.com/file/d/123", false}, // non-map subdomain
		{"https://google.com.evil.com/maps", false},    // suffix lookalike
		{"https://google.evil.io/maps", false},         // attacker TLD
		{"https://evil.example/maps", false},           // unrelated host
		{"javascript:alert(1)", false},                 // non-https scheme
		{"", false},                                    // empty
	}

	for _, tc := range cases {
		t.Run(tc.url, func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, tc.want, validation.IsValidMapsURL(tc.url))
		})
	}
}

func TestHasControlChars(t *testing.T) {
	t.Parallel()

	assert.False(t, validation.HasControlChars("kopi ☕️ cafe"))
	assert.False(t, validation.HasControlChars("café 東京"))
	assert.True(t, validation.HasControlChars("kopi\x00shop"))
	assert.True(t, validation.HasControlChars("kopi\nshop"))
	assert.True(t, validation.HasControlChars("kopi\x7fshop"))
}

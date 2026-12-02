package cities

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestFindAndDetectIPCity(t *testing.T) {
	t.Parallel()

	c, ok := Find("Tokyo")
	assert.True(t, ok)
	assert.Equal(t, "tokyo", c.ID)

	c, ok = Find("香港")
	assert.True(t, ok)
	assert.Equal(t, "hongkong", c.ID)

	c, ok = DetectIPCity("Nowhere", "JP")
	assert.True(t, ok)
	assert.Equal(t, "tokyo", c.ID)

	assert.Equal(t, "singapore", ResolveEffectiveCity("", "", ""))
	assert.Equal(t, "tokyo", ResolveEffectiveCity("Tokyo", "JP", ""))
	assert.Equal(t, "berlin", ResolveEffectiveCity("Tokyo", "JP", "Berlin"))
	assert.Equal(t, "singapore", ResolveEffectiveCity("Nowhere", "XX", "atlantis"))
}

func TestLookupTimezoneAndCountries(t *testing.T) {
	t.Parallel()

	assert.Equal(t, "Asia/Shanghai", LookupTimezone(31.2304, 121.4737))
	assert.Equal(t, "Europe/Lisbon", LookupTimezone(38.7223, -9.1393))
	assert.Equal(t, "", CountryCodeForTimezone(LookupTimezone(0, 0)))

	cc := CountryCodeForTimezone("Asia/Urumqi")
	assert.Equal(t, "CN", cc)
	assert.Equal(t, "China", LocalizedCountryName(cc, "en"))
	assert.Equal(t, "中国", LocalizedCountryName(cc, "zh"))

	assert.Equal(t, "PT", CountryCodeForRuntimeCityID("rt-europe-lisbon"))
	assert.Equal(t, "Portugal", LocalizedCountryName("PT", "en"))

	inCov := ResolveLocatedCity(1.3521, 103.8198, 50)
	assert.True(t, inCov.InCoverage)
	assert.NotNil(t, inCov.City)
	assert.Equal(t, "singapore", inCov.City.ID)
	assert.False(t, inCov.City.Runtime)

	outCov := ResolveLocatedCity(38.7223, -9.1393, 50)
	assert.False(t, outCov.InCoverage)
	assert.NotNil(t, outCov.City)
	assert.Equal(t, "rt-europe-lisbon", outCov.City.ID)
	assert.True(t, outCov.City.Runtime)
	assert.Equal(t, "Portugal", outCov.City.Name)

	ocean := ResolveLocatedCity(0, 0, 50)
	assert.False(t, ocean.InCoverage)
	assert.Nil(t, ocean.City)
}

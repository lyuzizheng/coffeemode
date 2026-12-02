package config_test

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/config"
)

func TestConfigValidate(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		cfg     config.Config
		wantErr error
	}{
		{
			name: "valid development config",
			cfg: config.Config{
				DatabaseURL: "postgres://user:pass@localhost:5432/db",
				ServerPort:  ":8080",
				Environment: "development",
			},
			wantErr: nil,
		},
		{
			name: "missing database_url",
			cfg: config.Config{
				ServerPort:  ":8080",
				Environment: "development",
			},
			wantErr: config.ErrMissingRequiredConfig,
		},
		{
			name: "invalid environment",
			cfg: config.Config{
				DatabaseURL: "postgres://user:pass@localhost:5432/db",
				ServerPort:  ":8080",
				Environment: "mars",
			},
			wantErr: config.ErrInvalidEnvironment,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := tc.cfg.Validate()
			if tc.wantErr == nil {
				assert.NoError(t, err)
			} else {
				assert.ErrorIs(t, err, tc.wantErr)
			}
		})
	}
}

func TestLoadProductConfigsFromRepoYAML(t *testing.T) {
	t.Parallel()

	appYAML := filepath.Join("..", "..", "web", "config", "app.yaml")
	rlYAML := filepath.Join("..", "..", "web", "config", "rate-limits.yaml")

	appCfg, err := config.LoadProductAppConfig(appYAML)
	require.NoError(t, err)
	assert.Equal(t, 10.0, appCfg.Search.MaxRadiusKm)
	assert.Equal(t, 50, appCfg.Cafes.ListLimitMax)
	assert.Equal(t, 20, appCfg.Feed.PageSize)
	assert.Equal(t, 6, appCfg.Checkins.PhotoCap)
	assert.Equal(t, 60, appCfg.RuntimeConfig.ResponseCache.SMaxAgeSeconds)
	assert.Equal(t, 300, appCfg.RuntimeConfig.ResponseCache.StaleWhileRevalidateSeconds)

	rlCfg, err := config.LoadRateLimitsConfig(rlYAML)
	require.NoError(t, err)
	require.Len(t, rlCfg["health"], 1)
	assert.Equal(t, 120, rlCfg["health"][0].MaxRequests)
	require.Len(t, rlCfg["search"], 3)
	assert.Equal(t, 200, rlCfg["search"][2].MaxRequests)
}

func TestLoadProductConfigsDefaultsFallback(t *testing.T) {
	t.Parallel()

	appCfg := config.DefaultProductAppConfig()
	assert.Equal(t, 10.0, appCfg.Search.MaxRadiusKm)
	assert.Equal(t, 60, appCfg.RuntimeConfig.ResponseCache.SMaxAgeSeconds)

	rlCfg := config.DefaultRateLimitsConfig()
	assert.Len(t, rlCfg["search"], 3)
}

func TestParseBetaMode(t *testing.T) {
	t.Parallel()

	cases := []struct {
		raw     string
		wantVal bool
		wantSet bool
		wantErr error
	}{
		{raw: "", wantVal: false, wantSet: false},
		{raw: "  ", wantVal: false, wantSet: false},
		{raw: "1", wantVal: true, wantSet: true},
		{raw: "true", wantVal: true, wantSet: true},
		{raw: "ON", wantVal: true, wantSet: true},
		{raw: "yes", wantVal: true, wantSet: true},
		{raw: "0", wantVal: false, wantSet: true},
		{raw: "false", wantVal: false, wantSet: true},
		{raw: "off", wantVal: false, wantSet: true},
		{raw: "NO", wantVal: false, wantSet: true},
		{raw: "maybe", wantErr: config.ErrInvalidBetaMode},
	}

	for _, tc := range cases {
		t.Run(tc.raw, func(t *testing.T) {
			t.Parallel()
			gotVal, gotSet, err := config.ParseBetaMode(tc.raw)
			if tc.wantErr != nil {
				assert.ErrorIs(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantSet, gotSet)
			assert.Equal(t, tc.wantVal, gotVal)
		})
	}
}

func TestLoadConfigCacheEnabledDefault(t *testing.T) {
	orig := config.AppConfig
	t.Cleanup(func() { config.AppConfig = orig })

	t.Setenv("CACHE_ENABLED", "")
	config.LoadConfig()
	assert.True(t, config.AppConfig.CacheEnabled)

	t.Setenv("CACHE_ENABLED", "false")
	config.LoadConfig()
	assert.False(t, config.AppConfig.CacheEnabled)
}

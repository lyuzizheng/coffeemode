// Package config loads runtime infrastructure configuration (YAML + environment
// variables) and CoffeeMode's typed product configuration (app.yaml, rate-limits.yaml).
package config

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/spf13/viper"

	"coffeemode-api/common/logger"
)

var (
	// ErrMissingRequiredConfig indicates one or more mandatory settings were not supplied.
	ErrMissingRequiredConfig = errors.New("missing required config")
	// ErrInvalidEnvironment indicates an unsupported ENVIRONMENT value.
	ErrInvalidEnvironment = errors.New("invalid environment")
	// ErrInvalidBetaMode indicates an unsupported BETA_MODE value.
	ErrInvalidBetaMode = errors.New("invalid BETA_MODE")
	// ErrInvalidServiceAccountID indicates SERVICE_ACCOUNT_ID is not a valid UUID.
	ErrInvalidServiceAccountID = errors.New("invalid SERVICE_ACCOUNT_ID")
)

const (
	defaultServerPort      = ":8080"
	defaultEnvironment     = "development"
	defaultCacheTTLSeconds = 300
)

// Config holds infrastructure and deployment configuration loaded via Viper.
type Config struct {
	// Environment: development | staging | production (also accepts local | testing | prod)
	Environment string `mapstructure:"environment"`
	AppVersion  string `mapstructure:"app_version"`

	// HTTP Server
	ServerPort string `mapstructure:"server_port"`
	SiteURL    string `mapstructure:"site_url"`

	// Postgres
	DatabaseURL           string `mapstructure:"database_url"`
	MigrationsDatabaseURL string `mapstructure:"migrator_database_url"`
	RunMigrationsOnBoot   bool   `mapstructure:"run_migrations_on_boot"`

	// Better Auth / Internal Auth Service
	AuthServiceURL    string `mapstructure:"auth_service_url"`
	AuthInternalToken string `mapstructure:"auth_internal_token"`

	// Upstream Workers (POI + Image)
	POIServiceURL     string `mapstructure:"poi_service_url"`
	POIServiceToken   string `mapstructure:"poi_service_token"`
	ImageServiceURL   string `mapstructure:"image_service_url"`
	ImageServiceToken string `mapstructure:"image_service_token"`

	// Cloudflare Turnstile
	TurnstileSecretKey     string `mapstructure:"turnstile_secret_key"`
	TurnstileSiteverifyURL string `mapstructure:"turnstile_siteverify_url"`

	// Apple MapKit JS
	AppleMapKitTeamID     string `mapstructure:"apple_mapkit_team_id"`
	AppleMapKitKeyID      string `mapstructure:"apple_mapkit_key_id"`
	AppleMapKitPrivateKey string `mapstructure:"apple_mapkit_private_key"`
	AppleMapKitOrigin     string `mapstructure:"apple_mapkit_origin"`

	// Cache
	CacheEnabled    bool   `mapstructure:"cache_enabled"`
	CacheBackend    string `mapstructure:"cache_backend"`
	CacheDefaultTTL int    `mapstructure:"cache_default_ttl_seconds"`

	// Product config file paths (optional overrides; default to ../web/config/*.yaml or embedded defaults)
	AppConfigPath        string `mapstructure:"app_config_path"`
	RateLimitsConfigPath string `mapstructure:"rate_limits_config_path"`

	// Access log skip paths (CSV env ACCESS_LOG_SKIP_PATHS)
	AccessLogSkipPaths []string `mapstructure:"access_log_skip_paths"`

	// CORS allowed origins override (CSV env CORS_ALLOWED_ORIGINS)
	CORSAllowedOrigins []string `mapstructure:"cors_allowed_origins"`

	// AllowedHosts for CSRF same-origin validation (CSV env ALLOWED_HOSTS or NEXT_PUBLIC_ALLOWED_HOSTS)
	AllowedHosts []string `mapstructure:"allowed_hosts"`

	// BetaMode overrides app.yaml beta.enabled when non-empty (env BETA_MODE: 1/on/true/yes or 0/off/false/no)
	BetaMode string `mapstructure:"beta_mode"`

	// ServiceAccountID overrides the default CafeMood service account UUID (env SERVICE_ACCOUNT_ID).
	ServiceAccountID string `mapstructure:"service_account_id"`
}

// AppConfig is the global runtime infrastructure configuration.
var AppConfig *Config

// Init loads Config and ProductConfig, validates Config, and exits fatally on invalid config.
func Init() {
	LoadConfig()
	if err := AppConfig.Validate(); err != nil {
		logger.CtxFatalf(context.Background(), "config validation failed: %v", err)
	}
	if err := LoadProductConfigs(AppConfig.AppConfigPath, AppConfig.RateLimitsConfigPath); err != nil {
		logger.CtxFatalf(context.Background(), "product config load failed: %v", err)
	}
}

// Validate checks that required runtime settings are present and valid.
func (c *Config) Validate() error {
	var missing []string
	if strings.TrimSpace(c.DatabaseURL) == "" {
		missing = append(missing, "database_url")
	}
	if strings.TrimSpace(c.ServerPort) == "" {
		missing = append(missing, "server_port")
	}
	if strings.TrimSpace(c.Environment) == "" {
		missing = append(missing, "environment")
	}
	if len(missing) > 0 {
		return fmt.Errorf("%w: %s", ErrMissingRequiredConfig, strings.Join(missing, ", "))
	}

	switch c.Environment {
	case "local", "development", "testing", "staging", "prod", "production":
	default:
		return fmt.Errorf(
			"%w: %q (must be one of: local, development, testing, staging, prod, production)",
			ErrInvalidEnvironment,
			c.Environment,
		)
	}

	if _, _, err := ParseBetaMode(c.BetaMode); err != nil {
		return err
	}
	if trimmed := strings.TrimSpace(c.ServiceAccountID); trimmed != "" {
		if _, err := uuid.Parse(trimmed); err != nil {
			return fmt.Errorf("%w: %q (must be a valid UUID)", ErrInvalidServiceAccountID, c.ServiceAccountID)
		}
	}
	return nil
}

// ParseBetaMode parses an optional BETA_MODE override string.
// Returns (false, false, nil) when raw is empty; returns ErrInvalidBetaMode for unrecognized values.
func ParseBetaMode(raw string) (enabled bool, isSet bool, err error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return false, false, nil
	}
	switch trimmed {
	case "1", "on", "true", "yes":
		return true, true, nil
	case "0", "off", "false", "no":
		return false, true, nil
	default:
		return false, false, fmt.Errorf("%w: got %q", ErrInvalidBetaMode, raw)
	}
}

// IsBetaEnabled reports whether closed-beta admission is active, combining the
// BETA_MODE deployment override with ProductConfig.Beta.Enabled.
// Fails closed (returns true) if BETA_MODE holds an invalid value.
func IsBetaEnabled() bool {
	productEnabled := true
	if ProductConfig != nil {
		productEnabled = ProductConfig.Beta.Enabled
	}
	betaMode := ""
	if AppConfig != nil {
		betaMode = AppConfig.BetaMode
	}
	enabled, isSet, err := ParseBetaMode(betaMode)
	if err != nil {
		return true
	}
	if isSet {
		return enabled
	}
	return productEnabled
}

// IsProduction reports whether the deployment environment is production.
func (c *Config) IsProduction() bool {
	if c == nil {
		return false
	}
	return c.Environment == "prod" || c.Environment == "production"
}

// LoadConfig reads config.yml (if present) and environment variables into AppConfig.
func LoadConfig() {
	v := viper.New()
	v.SetDefault("cache_enabled", true)
	v.SetDefault("CACHE_ENABLED", true)
	v.SetConfigFile("config.yml")
	_ = v.ReadInConfig() //nolint:errcheck // missing config.yml is expected in container deployments
	v.AutomaticEnv()
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))

	cfg := loadRawConfig(v)
	applyConfigDefaults(v, cfg)
	AppConfig = cfg
}

func loadRawConfig(v *viper.Viper) *Config {
	return &Config{
		Environment:            firstNonEmpty(v.GetString("APP_ENV"), v.GetString("ENVIRONMENT")),
		AppVersion:             v.GetString("APP_VERSION"),
		ServerPort:             firstNonEmpty(v.GetString("SERVER_PORT"), v.GetString("PORT")),
		SiteURL:                firstNonEmpty(v.GetString("SITE_URL"), v.GetString("NEXT_PUBLIC_SITE_URL")),
		DatabaseURL:            firstNonEmpty(v.GetString("DATABASE_URL"), v.GetString("POSTGRES_CONNECTION_STRING")),
		MigrationsDatabaseURL:  v.GetString("MIGRATOR_DATABASE_URL"),
		RunMigrationsOnBoot:    v.GetBool("RUN_MIGRATIONS_ON_BOOT"),
		AuthServiceURL:         v.GetString("AUTH_SERVICE_URL"),
		AuthInternalToken:      v.GetString("AUTH_INTERNAL_TOKEN"),
		POIServiceURL:          v.GetString("POI_SERVICE_URL"),
		POIServiceToken:        v.GetString("POI_SERVICE_TOKEN"),
		ImageServiceURL:        v.GetString("IMAGE_SERVICE_URL"),
		ImageServiceToken:      v.GetString("IMAGE_SERVICE_TOKEN"),
		TurnstileSecretKey:     v.GetString("TURNSTILE_SECRET_KEY"),
		TurnstileSiteverifyURL: v.GetString("TURNSTILE_SITEVERIFY_URL"),
		AppleMapKitTeamID:      v.GetString("APPLE_MAPKIT_TEAM_ID"),
		AppleMapKitKeyID:       v.GetString("APPLE_MAPKIT_KEY_ID"),
		AppleMapKitPrivateKey:  v.GetString("APPLE_MAPKIT_PRIVATE_KEY"),
		AppleMapKitOrigin:      v.GetString("APPLE_MAPKIT_ORIGIN"),
		CacheEnabled:           v.GetBool("CACHE_ENABLED"),
		CacheBackend:           v.GetString("CACHE_BACKEND"),
		CacheDefaultTTL:        v.GetInt("CACHE_DEFAULT_TTL_SECONDS"),
		AppConfigPath:          v.GetString("APP_CONFIG_PATH"),
		RateLimitsConfigPath:   v.GetString("RATE_LIMITS_CONFIG_PATH"),
		AccessLogSkipPaths:     splitCSV(v.GetString("ACCESS_LOG_SKIP_PATHS")),
		CORSAllowedOrigins:     splitCSV(v.GetString("CORS_ALLOWED_ORIGINS")),
		AllowedHosts:           splitCSV(firstNonEmpty(v.GetString("ALLOWED_HOSTS"), v.GetString("NEXT_PUBLIC_ALLOWED_HOSTS"))),
		BetaMode:               v.GetString("BETA_MODE"),
		ServiceAccountID:       v.GetString("SERVICE_ACCOUNT_ID"),
	}
}

func applyConfigDefaults(v *viper.Viper, c *Config) {
	c.Environment = firstNonEmpty(c.Environment, v.GetString("environment"), defaultEnvironment)
	c.AppVersion = firstNonEmpty(c.AppVersion, v.GetString("app_version"), "development")

	c.ServerPort = firstNonEmpty(c.ServerPort, v.GetString("server_port"), defaultServerPort)
	if !strings.HasPrefix(c.ServerPort, ":") && !strings.Contains(c.ServerPort, ":") {
		c.ServerPort = ":" + c.ServerPort
	}

	c.SiteURL = firstNonEmpty(c.SiteURL, v.GetString("site_url"), "http://localhost:3000")
	c.DatabaseURL = firstNonEmpty(c.DatabaseURL, v.GetString("database_url"))
	c.MigrationsDatabaseURL = firstNonEmpty(c.MigrationsDatabaseURL, v.GetString("migrator_database_url"), c.DatabaseURL)
	c.AuthServiceURL = firstNonEmpty(c.AuthServiceURL, v.GetString("auth_service_url"))
	c.AuthInternalToken = firstNonEmpty(c.AuthInternalToken, v.GetString("auth_internal_token"))
	c.POIServiceURL = firstNonEmpty(c.POIServiceURL, v.GetString("poi_service_url"))
	c.POIServiceToken = firstNonEmpty(c.POIServiceToken, v.GetString("poi_service_token"))
	c.ImageServiceURL = firstNonEmpty(c.ImageServiceURL, v.GetString("image_service_url"))
	c.ImageServiceToken = firstNonEmpty(c.ImageServiceToken, v.GetString("image_service_token"))
	c.TurnstileSecretKey = firstNonEmpty(c.TurnstileSecretKey, v.GetString("turnstile_secret_key"))
	c.TurnstileSiteverifyURL = firstNonEmpty(c.TurnstileSiteverifyURL, v.GetString("turnstile_siteverify_url"))
	c.AppleMapKitTeamID = firstNonEmpty(c.AppleMapKitTeamID, v.GetString("apple_mapkit_team_id"))
	c.AppleMapKitKeyID = firstNonEmpty(c.AppleMapKitKeyID, v.GetString("apple_mapkit_key_id"))
	c.AppleMapKitPrivateKey = firstNonEmpty(c.AppleMapKitPrivateKey, v.GetString("apple_mapkit_private_key"))
	c.AppleMapKitOrigin = firstNonEmpty(c.AppleMapKitOrigin, v.GetString("apple_mapkit_origin"))
	c.AppConfigPath = firstNonEmpty(c.AppConfigPath, v.GetString("app_config_path"))
	c.RateLimitsConfigPath = firstNonEmpty(c.RateLimitsConfigPath, v.GetString("rate_limits_config_path"))

	if c.CacheBackend == "" {
		c.CacheBackend = firstNonEmpty(v.GetString("cache_backend"), "memory")
	}
	if c.CacheDefaultTTL <= 0 {
		c.CacheDefaultTTL = defaultCacheTTLSeconds
	}
}

func firstNonEmpty(values ...string) string {
	for _, val := range values {
		if trimmed := strings.TrimSpace(val); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func splitCSV(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

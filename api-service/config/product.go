package config

import (
	"fmt"
	"os"
	"path/filepath"

	"gopkg.in/yaml.v3"
)

// ProductAppConfig mirrors web/config/app.yaml product parameters.
type ProductAppConfig struct {
	Search        SearchProductConfig       `yaml:"search"`
	Stats         StatsProductConfig        `yaml:"stats"`
	Cafes         CafesProductConfig        `yaml:"cafes"`
	Feed          FeedProductConfig         `yaml:"feed"`
	Discovery     DiscoveryProductConfig    `yaml:"discovery"`
	Onboarding    OnboardingProductConfig   `yaml:"onboarding"`
	SEO           SEOProductConfig          `yaml:"seo"`
	Checkins      CheckinsProductConfig     `yaml:"checkins"`
	PromptQueue   PromptQueueProductConfig  `yaml:"promptQueue"`
	Profile       ProfileProductConfig      `yaml:"profile"`
	Images        ImagesProductConfig       `yaml:"images"`
	Validation    ValidationProductConfig   `yaml:"validation"`
	RuntimeConfig RuntimeCacheProductConfig `yaml:"runtimeConfig"`
	Beta          BetaProductConfig         `yaml:"beta"`
}

type SearchProductConfig struct {
	MaxRadiusKm            float64 `yaml:"maxRadiusKm"`
	DefaultSuggestionLimit int     `yaml:"defaultSuggestionLimit"`
	MaxSuggestionLimit     int     `yaml:"maxSuggestionLimit"`
	WeakResultsThreshold   int     `yaml:"weakResultsThreshold"`
	DBFetchCap             int     `yaml:"dbFetchCap"`
	MinPoiQueryLength      int     `yaml:"minPoiQueryLength"`
	MinRelevanceScore      int     `yaml:"minRelevanceScore"`
	RankingMode            string  `yaml:"rankingMode"`
	EdgeCache              struct {
		TTLSeconds int `yaml:"ttlSeconds"`
		MaxEntries int `yaml:"maxEntries"`
	} `yaml:"edgeCache"`
	RelevanceWeights struct {
		ExactNameMatch int `yaml:"exactNameMatch"`
		PrefixMatch    int `yaml:"prefixMatch"`
		FuzzyMatch     int `yaml:"fuzzyMatch"`
		SecondaryMatch int `yaml:"secondaryMatch"`
	} `yaml:"relevanceWeights"`
	ExternalSources struct {
		Google bool `yaml:"google"`
		Apple  bool `yaml:"apple"`
	} `yaml:"externalSources"`
	GoodFirst struct {
		ExperienceMin int `yaml:"experienceMin"`
		CompositeMin  int `yaml:"compositeMin"`
		Boost         int `yaml:"boost"`
	} `yaml:"goodFirst"`
	ResponseCache struct {
		MaxAgeSeconds               int `yaml:"maxAgeSeconds"`
		StaleWhileRevalidateSeconds int `yaml:"staleWhileRevalidateSeconds"`
	} `yaml:"responseCache"`
}

type StatsProductConfig struct {
	DimWeights struct {
		Wifi    float64 `yaml:"wifi"`
		Outlets float64 `yaml:"outlets"`
		Seats   float64 `yaml:"seats"`
		Temp    float64 `yaml:"temp"`
		Coffee  float64 `yaml:"coffee"`
	} `yaml:"dimWeights"`
	RecencyDecay float64 `yaml:"recencyDecay"`
}

type CafesProductConfig struct {
	ListLimitMax        int     `yaml:"listLimitMax"`
	PlaceProximityMaxKm float64 `yaml:"placeProximityMaxKm"`
}

type FeedProductConfig struct {
	PageSize int `yaml:"pageSize"`
	Helpful  struct {
		HalfLifeDays          int `yaml:"halfLifeDays"`
		SnapshotRetentionDays int `yaml:"snapshotRetentionDays"`
	} `yaml:"helpful"`
}

type DiscoveryProductConfig struct {
	DefaultCenter struct {
		Lat float64 `yaml:"lat"`
		Lng float64 `yaml:"lng"`
	} `yaml:"defaultCenter"`
}

type OnboardingProductConfig struct {
	CityCoverageKm       float64 `yaml:"cityCoverageKm"`
	GeolocationTimeoutMs int     `yaml:"geolocationTimeoutMs"`
}

type SEOProductConfig struct {
	RecoveryLimit int `yaml:"recoveryLimit"`
}

type CheckinsProductConfig struct {
	PhotoCap             int `yaml:"photoCap"`
	NoteMaxChars         int `yaml:"noteMaxChars"`
	PendingDraftTTLHours int `yaml:"pendingDraftTtlHours"`
	RevisitWindowHours   int `yaml:"revisitWindowHours"`
}

type PromptQueueProductConfig struct {
	MinAgeHours     int `yaml:"minAgeHours"`
	ExpiryDays      int `yaml:"expiryDays"`
	ReaskDelayHours int `yaml:"reaskDelayHours"`
	MaxReasks       int `yaml:"maxReasks"`
	AutoCollapseMs  int `yaml:"autoCollapseMs"`
}

type ProfileProductConfig struct {
	ListLimitMax        int `yaml:"listLimitMax"`
	ListPageSize        int `yaml:"listPageSize"`
	DisplayNameMaxChars int `yaml:"displayNameMaxChars"`
	RecentSearchesMax   int `yaml:"recentSearchesMax"`
	Handle              struct {
		MinChars            int `yaml:"minChars"`
		MaxChars            int `yaml:"maxChars"`
		ChangeCooldownDays  int `yaml:"changeCooldownDays"`
		SlugMaxChars        int `yaml:"slugMaxChars"`
		GenerateMaxAttempts int `yaml:"generateMaxAttempts"`
	} `yaml:"handle"`
}

type ImagesProductConfig struct {
	MaxOriginalDimension int `yaml:"maxOriginalDimension"`
	WebpQuality          int `yaml:"webpQuality"`
	WorkerTimeoutMs      int `yaml:"workerTimeoutMs"`
	R2DownloadTimeoutMs  int `yaml:"r2DownloadTimeoutMs"`
	R2UploadTimeoutMs    int `yaml:"r2UploadTimeoutMs"`
	DownloadSlackBytes   int `yaml:"downloadSlackBytes"`
}

type ValidationProductConfig struct {
	CafeAddressMaxChars     int `yaml:"cafeAddressMaxChars"`
	ProfileCityMaxChars     int `yaml:"profileCityMaxChars"`
	ProfileCityNameMaxChars int `yaml:"profileCityNameMaxChars"`
}

type RuntimeCacheProductConfig struct {
	ResponseCache struct {
		SMaxAgeSeconds              int `yaml:"sMaxAgeSeconds"`
		StaleWhileRevalidateSeconds int `yaml:"staleWhileRevalidateSeconds"`
	} `yaml:"responseCache"`
}

type BetaProductConfig struct {
	Enabled     bool     `yaml:"enabled"`
	PublicPaths []string `yaml:"publicPaths"`
	InviteEmail string   `yaml:"inviteEmail"`
}

// RateLimitWindow represents a single rate-limit bucket window.
type RateLimitWindow struct {
	WindowMs    int `yaml:"windowMs"`
	MaxRequests int `yaml:"maxRequests"`
}

// RateLimitBucket accepts either a single object or a list of windows in rate-limits.yaml.
type RateLimitBucket []RateLimitWindow

// UnmarshalYAML decodes either a single RateLimitWindow mapping or a sequence of windows.
func (b *RateLimitBucket) UnmarshalYAML(value *yaml.Node) error {
	switch value.Kind {
	case yaml.MappingNode:
		var single RateLimitWindow
		if err := value.Decode(&single); err != nil {
			return err
		}
		*b = RateLimitBucket{single}
		return nil
	case yaml.SequenceNode:
		var list []RateLimitWindow
		if err := value.Decode(&list); err != nil {
			return err
		}
		*b = list
		return nil
	default:
		return fmt.Errorf("rate-limit bucket must be mapping or sequence, got kind %d", value.Kind)
	}
}

// RateLimitsConfig maps bucket name -> windows (matching web/config/rate-limits.yaml).
type RateLimitsConfig map[string]RateLimitBucket

var (
	// ProductConfig is the active ProductAppConfig (defaults overridden by app.yaml when found).
	ProductConfig = DefaultProductAppConfig()
	// RateLimits is the active RateLimitsConfig (defaults overridden by rate-limits.yaml when found).
	RateLimits = DefaultRateLimitsConfig()
)

// DefaultProductAppConfig returns CoffeeMode's compiled-in defaults matching web/config/app.yaml.
func DefaultProductAppConfig() *ProductAppConfig {
	cfg := &ProductAppConfig{}
	cfg.Search.MaxRadiusKm = 10
	cfg.Search.DefaultSuggestionLimit = 10
	cfg.Search.MaxSuggestionLimit = 10
	cfg.Search.WeakResultsThreshold = 3
	cfg.Search.DBFetchCap = 100
	cfg.Search.EdgeCache.TTLSeconds = 60
	cfg.Search.EdgeCache.MaxEntries = 500
	cfg.Search.MinPoiQueryLength = 3
	cfg.Search.RelevanceWeights.ExactNameMatch = 100
	cfg.Search.RelevanceWeights.PrefixMatch = 80
	cfg.Search.RelevanceWeights.FuzzyMatch = 50
	cfg.Search.RelevanceWeights.SecondaryMatch = 10
	cfg.Search.MinRelevanceScore = 50
	cfg.Search.ExternalSources.Google = true
	cfg.Search.RankingMode = "relevance"
	cfg.Search.GoodFirst.ExperienceMin = 80
	cfg.Search.GoodFirst.CompositeMin = 75
	cfg.Search.GoodFirst.Boost = 10
	cfg.Search.ResponseCache.MaxAgeSeconds = 10
	cfg.Search.ResponseCache.StaleWhileRevalidateSeconds = 30

	cfg.Stats.DimWeights.Wifi = 0.3
	cfg.Stats.DimWeights.Outlets = 0.2
	cfg.Stats.DimWeights.Seats = 0.2
	cfg.Stats.DimWeights.Temp = 0.15
	cfg.Stats.DimWeights.Coffee = 0.15
	cfg.Stats.RecencyDecay = 0.6

	cfg.Cafes.ListLimitMax = 50
	cfg.Cafes.PlaceProximityMaxKm = 5

	cfg.Feed.PageSize = 20
	cfg.Feed.Helpful.HalfLifeDays = 14
	cfg.Feed.Helpful.SnapshotRetentionDays = 7

	cfg.Discovery.DefaultCenter.Lat = 1.35
	cfg.Discovery.DefaultCenter.Lng = 103.8

	cfg.Onboarding.CityCoverageKm = 50
	cfg.Onboarding.GeolocationTimeoutMs = 10000

	cfg.SEO.RecoveryLimit = 5

	cfg.Checkins.PhotoCap = 6
	cfg.Checkins.NoteMaxChars = 500
	cfg.Checkins.PendingDraftTTLHours = 72
	cfg.Checkins.RevisitWindowHours = 24

	cfg.PromptQueue.MinAgeHours = 24
	cfg.PromptQueue.ExpiryDays = 90
	cfg.PromptQueue.ReaskDelayHours = 24
	cfg.PromptQueue.MaxReasks = 2
	cfg.PromptQueue.AutoCollapseMs = 8000

	cfg.Profile.ListLimitMax = 50
	cfg.Profile.ListPageSize = 20
	cfg.Profile.DisplayNameMaxChars = 24
	cfg.Profile.RecentSearchesMax = 20
	cfg.Profile.Handle.MinChars = 3
	cfg.Profile.Handle.MaxChars = 30
	cfg.Profile.Handle.ChangeCooldownDays = 7
	cfg.Profile.Handle.SlugMaxChars = 25
	cfg.Profile.Handle.GenerateMaxAttempts = 10

	cfg.Images.MaxOriginalDimension = 4096
	cfg.Images.WebpQuality = 80
	cfg.Images.WorkerTimeoutMs = 5000
	cfg.Images.R2DownloadTimeoutMs = 30000
	cfg.Images.R2UploadTimeoutMs = 30000
	cfg.Images.DownloadSlackBytes = 524288

	cfg.Validation.CafeAddressMaxChars = 300
	cfg.Validation.ProfileCityMaxChars = 50
	cfg.Validation.ProfileCityNameMaxChars = 80

	cfg.RuntimeConfig.ResponseCache.SMaxAgeSeconds = 60
	cfg.RuntimeConfig.ResponseCache.StaleWhileRevalidateSeconds = 300

	cfg.Beta.Enabled = true
	return cfg
}

// DefaultRateLimitsConfig returns CoffeeMode's compiled-in rate limit buckets matching web/config/rate-limits.yaml.
func DefaultRateLimitsConfig() RateLimitsConfig {
	return RateLimitsConfig{
		"cafes-read":          {{WindowMs: 60000, MaxRequests: 120}},
		"cafes-write":         {{WindowMs: 60000, MaxRequests: 10}},
		"images":              {{WindowMs: 60000, MaxRequests: 10}},
		"places":              {{WindowMs: 60000, MaxRequests: 30}},
		"places-autocomplete": {{WindowMs: 60000, MaxRequests: 120}},
		"search": {
			{WindowMs: 60000, MaxRequests: 30},
			{WindowMs: 3600000, MaxRequests: 100},
			{WindowMs: 86400000, MaxRequests: 200},
		},
		"profile-read":   {{WindowMs: 60000, MaxRequests: 30}},
		"profile-write":  {{WindowMs: 60000, MaxRequests: 10}},
		"profile-export": {{WindowMs: 60000, MaxRequests: 5}},
		"identity-write": {{WindowMs: 60000, MaxRequests: 10}},
		"onboarding":     {{WindowMs: 60000, MaxRequests: 10}},
		"heartbeat":      {{WindowMs: 60000, MaxRequests: 30}},
		"runtime-config": {{WindowMs: 60000, MaxRequests: 30}},
		"health":         {{WindowMs: 60000, MaxRequests: 120}},
	}
}

// LoadProductConfigs loads app.yaml and rate-limits.yaml if found (checking explicit paths
// first, then standard relative locations), falling back cleanly to compiled-in defaults.
func LoadProductConfigs(appPath, rateLimitsPath string) error {
	appCfg, err := LoadProductAppConfig(appPath)
	if err != nil {
		return err
	}
	ProductConfig = appCfg

	rlCfg, err := LoadRateLimitsConfig(rateLimitsPath)
	if err != nil {
		return err
	}
	RateLimits = rlCfg
	return nil
}

// LoadProductAppConfig reads app.yaml from explicit path or standard fallback locations.
// If no file is found and explicitPath is empty, DefaultProductAppConfig() is returned.
func LoadProductAppConfig(explicitPath string) (*ProductAppConfig, error) {
	cfg := DefaultProductAppConfig()
	path, found := resolveConfigPath(explicitPath, []string{
		"config/app.yaml",
		"../web/config/app.yaml",
	})
	if !found {
		if explicitPath != "" {
			return nil, fmt.Errorf("app config file not found: %s", explicitPath)
		}
		return cfg, nil
	}
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("reading app config %s: %w", path, err)
	}
	if err := yaml.Unmarshal(raw, cfg); err != nil {
		return nil, fmt.Errorf("parsing app config %s: %w", path, err)
	}
	return cfg, nil
}

// LoadRateLimitsConfig reads rate-limits.yaml from explicit path or standard fallback locations.
// If no file is found and explicitPath is empty, DefaultRateLimitsConfig() is returned.
func LoadRateLimitsConfig(explicitPath string) (RateLimitsConfig, error) {
	cfg := DefaultRateLimitsConfig()
	path, found := resolveConfigPath(explicitPath, []string{
		"config/rate-limits.yaml",
		"../web/config/rate-limits.yaml",
	})
	if !found {
		if explicitPath != "" {
			return nil, fmt.Errorf("rate-limits config file not found: %s", explicitPath)
		}
		return cfg, nil
	}
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("reading rate-limits config %s: %w", path, err)
	}
	parsed := make(RateLimitsConfig)
	if err := yaml.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("parsing rate-limits config %s: %w", path, err)
	}
	for k, v := range parsed {
		cfg[k] = v
	}
	return cfg, nil
}

func resolveConfigPath(explicitPath string, candidates []string) (string, bool) {
	if explicitPath != "" {
		if _, err := os.Stat(explicitPath); err == nil {
			return explicitPath, true
		}
		return "", false
	}
	for _, candidate := range candidates {
		if _, err := os.Stat(candidate); err == nil {
			return candidate, true
		}
	}
	return "", false
}

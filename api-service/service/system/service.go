// Package system implements liveness, database heartbeat, and runtime_config services.
package system

import (
	"context"
	"fmt"
	"time"

	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/config"
	dalsystem "coffeemode-api/dal/system"
	"coffeemode-api/dto"
	"coffeemode-api/integration/mapkit"
	"coffeemode-api/util"
)

// Clock abstracts time for deterministic unit tests.
type Clock interface {
	Now() time.Time
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now().UTC() }

// Service defines system domain operations.
type Service interface {
	Health(ctx context.Context) *dto.HealthResponse
	Heartbeat(ctx context.Context) (*dto.HeartbeatResponse, error)
	GetRuntimeConfig(ctx context.Context) (*dto.RuntimeConfigResponse, error)
	ConfigCacheControl() string
}

type service struct {
	repo         dalsystem.Repository
	clock        Clock
	bootTime     string
	version      string
	env          string
	mapkitClient mapkit.Client
}

var instance Service

// Init initializes the singleton system service.
func Init(repo dalsystem.Repository, version, env string, mapkitClient mapkit.Client) {
	instance = NewService(repo, systemClock{}, version, env, mapkitClient)
}

// GetService returns the singleton system service.
func GetService() Service {
	return instance
}

// NewService constructs a system Service with injectable dependencies.
func NewService(repo dalsystem.Repository, clock Clock, version, env string, mapkitClient ...mapkit.Client) Service {
	if clock == nil {
		clock = systemClock{}
	}
	if version == "" {
		version = "development"
	}
	if env == "" {
		env = "development"
	}
	var mk mapkit.Client
	if len(mapkitClient) > 0 {
		mk = mapkitClient[0]
	}
	return &service{
		repo:         repo,
		clock:        clock,
		bootTime:     clock.Now().UTC().Format(time.RFC3339Nano),
		version:      version,
		env:          env,
		mapkitClient: mk,
	}
}

func (s *service) Health(_ context.Context) *dto.HealthResponse {
	return &dto.HealthResponse{
		OK:       true,
		Version:  s.version,
		BootTime: s.bootTime,
	}
}

func (s *service) Heartbeat(ctx context.Context) (*dto.HeartbeatResponse, error) {
	if s.repo == nil {
		logger.CtxError(ctx, "heartbeat failed: repository not initialized")
		return nil, errs.ErrDBUnavailable
	}
	if err := s.repo.Ping(ctx); err != nil {
		logger.CtxError(ctx, "heartbeat database ping failed", zap.Error(err))
		return nil, errs.ErrDBUnavailable
	}
	return &dto.HeartbeatResponse{
		OK:      true,
		Env:     s.env,
		Version: s.version,
		DB:      "up",
		TS:      s.clock.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}

func (s *service) GetRuntimeConfig(ctx context.Context) (*dto.RuntimeConfigResponse, error) {
	if s.repo == nil {
		return nil, errs.ErrDBUnavailable
	}
	rows, err := s.repo.ListActiveRuntimeConfig(ctx, []string{"banners"})
	if err != nil {
		logger.CtxError(ctx, "list runtime_config failed", zap.Error(err))
		return nil, errs.ErrDatabase
	}

	now := s.clock.Now().UTC()
	banners := make([]dto.RuntimeBanner, 0)
	for _, row := range rows {
		if row.Key != "banners" {
			continue
		}
		banners = parseLiveBanners(row.Value, now)
	}
	return &dto.RuntimeConfigResponse{
		Banners:          banners,
		MapKitConfigured: s.mapkitClient != nil && s.mapkitClient.IsConfigured(),
	}, nil
}

func (s *service) ConfigCacheControl() string {
	sMaxAge := 60
	swr := 300
	if config.ProductConfig != nil {
		rc := config.ProductConfig.RuntimeConfig.ResponseCache
		if rc.SMaxAgeSeconds > 0 {
			sMaxAge = rc.SMaxAgeSeconds
		}
		if rc.StaleWhileRevalidateSeconds > 0 {
			swr = rc.StaleWhileRevalidateSeconds
		}
	}
	return fmt.Sprintf("public, s-maxage=%d, stale-while-revalidate=%d", sMaxAge, swr)
}

var validBannerKinds = map[string]struct{}{
	"maintenance": {},
	"outage":      {},
	"feature":     {},
	"editorial":   {},
}

// parseLiveBanners mirrors web/lib/runtime-banners.ts shape guards and expiry filtering.
// Malformed operator JSON degrades to an empty slice rather than 500ing /api/config.
func parseLiveBanners(raw []byte, now time.Time) []dto.RuntimeBanner {
	var items []any
	if err := util.Unmarshal(raw, &items); err != nil || len(items) == 0 {
		return []dto.RuntimeBanner{}
	}
	result := make([]dto.RuntimeBanner, 0, len(items))
	for _, item := range items {
		banner, ok := parseSingleBanner(item, now)
		if ok {
			result = append(result, banner)
		}
	}
	return result
}

func parseSingleBanner(item any, now time.Time) (dto.RuntimeBanner, bool) {
	obj, ok := item.(map[string]any)
	if !ok {
		return dto.RuntimeBanner{}, false
	}

	id, ok := obj["id"].(string)
	if !ok || id == "" {
		return dto.RuntimeBanner{}, false
	}
	kind, ok := obj["kind"].(string)
	if !ok {
		return dto.RuntimeBanner{}, false
	}
	if _, valid := validBannerKinds[kind]; !valid {
		return dto.RuntimeBanner{}, false
	}

	textMap, ok := parseLocaleMap(obj["text"])
	if !ok {
		return dto.RuntimeBanner{}, false
	}

	banner := dto.RuntimeBanner{
		ID:   id,
		Kind: kind,
		Text: textMap,
	}

	if rawHref, exists := obj["href"]; exists {
		href, ok := rawHref.(string)
		if !ok {
			return dto.RuntimeBanner{}, false
		}
		banner.Href = &href
	}

	if rawExp, exists := obj["expiresAt"]; exists {
		exp, ok := rawExp.(string)
		if !ok {
			return dto.RuntimeBanner{}, false
		}
		if !isBannerLive(exp, now) {
			return dto.RuntimeBanner{}, false
		}
		banner.ExpiresAt = &exp
	}

	return banner, true
}

func parseLocaleMap(raw any) (map[string]string, bool) {
	rawMap, ok := raw.(map[string]any)
	if !ok {
		return nil, false
	}
	out := make(map[string]string, len(rawMap))
	for k, v := range rawMap {
		s, ok := v.(string)
		if !ok || s == "" {
			return nil, false
		}
		out[k] = s
	}
	return out, true
}

// isBannerLive matches web/lib/runtime-banners.ts: unparseable timestamps remain live,
// valid timestamps must be strictly greater than now.
func isBannerLive(expiresAt string, now time.Time) bool {
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, expiresAt); err == nil {
			return t.After(now)
		}
	}
	return true
}

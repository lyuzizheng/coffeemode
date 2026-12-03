// Package search implements CoffeeMode's unified search fan-out (own cafes + stored POIs + optional live predictions),
// deduplication, relevance/good_first ranking, versioned in-memory caching, and search.telemetry logging.
package search

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"coffeemode-api/common/logger"
	"coffeemode-api/config"
	dalsearch "coffeemode-api/dal/search"
	"coffeemode-api/dto"
	"coffeemode-api/integration/poiservice"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util/async"
)

const (
	SearchModeStoredOnly = "stored_only"
	SearchModeLive       = "live"

	CacheStateHit    = "hit"
	CacheStateMiss   = "miss"
	CacheStateBypass = "bypass"
)

// Service defines the unified search domain operations.
type Service interface {
	ExecuteCached(ctx context.Context, filters Filters) (*dto.SearchExecutionResult, error)
	Execute(ctx context.Context, filters Filters, instant time.Time, cacheStatus string) (*dto.SearchExecutionResult, error)
	ClearCache()
}

type serviceImpl struct {
	repo  dalsearch.Repository
	poi   poiservice.Client
	cache *MemoryCache
	nowFn func() time.Time
}

var defaultService Service

// Init initializes the package-level search Service singleton.
func Init(repo dalsearch.Repository, poi poiservice.Client) {
	defaultService = NewService(repo, poi)
}

// GetService returns the initialized search Service singleton.
func GetService() Service {
	return defaultService
}

// SetService overrides the package-level search Service (intended for unit tests).
func SetService(s Service) {
	defaultService = s
}

// NewService constructs a search Service with an in-memory versioned cache.
func NewService(repo dalsearch.Repository, poi poiservice.Client) Service {
	return &serviceImpl{
		repo:  repo,
		poi:   poi,
		cache: NewMemoryCache(),
		nowFn: time.Now,
	}
}

func (s *serviceImpl) ClearCache() {
	if s.cache != nil {
		s.cache.Clear()
	}
}

// ExecuteCached checks cafesDataVersion(), serves fresh cache hits, and fills on miss/bypass.
func (s *serviceImpl) ExecuteCached(ctx context.Context, filters Filters) (*dto.SearchExecutionResult, error) {
	now := s.nowFn().UTC()
	version, versionErr := s.repo.CafesDataVersion(ctx)
	hasVersion := versionErr == nil && version != ""
	key := CacheKey(filters, now)

	if hasVersion {
		if cached, mode, ok := s.cache.Get(key, version, now); ok {
			if mode == "" {
				mode = SearchModeStoredOnly
			}
			emitSearchTelemetry(ctx, telemetryFields{
				mode:        mode,
				durationMs:  0,
				truncated:   cached.TotalCount > len(cached.Results),
				poiDegraded: isPOIDegraded(cached.Warnings),
				cache:       CacheStateHit,
			})
			return &dto.SearchExecutionResult{
				Response:   cached,
				SearchMode: mode,
				CacheState: CacheStateHit,
			}, nil
		}
	}

	cacheState := CacheStateBypass
	if hasVersion {
		cacheState = CacheStateMiss
	}
	res, err := s.Execute(ctx, filters, now, cacheState)
	if err != nil {
		return nil, err
	}
	if hasVersion && res.SearchMode != SearchModeLive && res.Response != nil && !isPOIDegraded(res.Response.Warnings) {
		s.cache.Set(key, version, res.SearchMode, res.Response, now)
	}
	return res, nil
}

type branchResults struct {
	rawCafes      []dalsearch.CafeSearchRow
	filteredCafes []cafeCandidate
	cafeErr       error

	storedPOIs   []poiservice.POI
	storedFailed bool

	livePredictions []poiservice.PlacePrediction
	liveSession     string
	liveFailed      bool
}

type cafeCandidate struct {
	summary       dto.CafeSummary
	googlePlaceID *string
	applePOIID    *string
}

// Execute fans out the 3 search branches concurrently, deduplicates, filters, sorts, and caps at top-10.
func (s *serviceImpl) Execute(
	ctx context.Context,
	filters Filters,
	instant time.Time,
	cacheStatus string,
) (*dto.SearchExecutionResult, error) {
	if instant.IsZero() {
		instant = s.nowFn().UTC()
	}
	if cacheStatus == "" {
		cacheStatus = CacheStateBypass
	}
	startTime := time.Now()
	refPoint := ResolveReferencePoint(filters.Lat, filters.Lng, filters.City)
	poiQuery := resolvePOIQuery(filters)
	wantLive := poiQuery != "" && filters.IncludeLive

	br := s.runBranches(ctx, filters, instant, refPoint, poiQuery, wantLive)
	if br.cafeErr != nil {
		return nil, br.cafeErr
	}

	var warnings []string
	searchMode := SearchModeStoredOnly
	if br.storedFailed {
		warnings = append(warnings, "poi_unavailable")
	}
	if wantLive {
		searchMode = SearchModeLive
		if br.liveFailed {
			warnings = append(warnings, "live_poi_unavailable")
		}
	}

	items := assembleItems(br, refPoint, wantLive)
	ranked := truncateAndSort(items, filters)

	totalCount := len(ranked)
	isWeak := totalCount < config.ProductConfig.Search.WeakResultsThreshold
	limit := resolveSuggestionLimit(filters.Limit)
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	if ranked == nil {
		ranked = []dto.SearchResultItem{}
	}

	durationMs := time.Since(startTime).Milliseconds()
	emitSearchTelemetry(ctx, telemetryFields{
		mode:        searchMode,
		durationMs:  durationMs,
		truncated:   totalCount > len(ranked),
		poiDegraded: isPOIDegraded(warnings),
		cache:       cacheStatus,
	})

	return &dto.SearchExecutionResult{
		Response: &dto.SearchResponse{
			Results:        ranked,
			TotalCount:     totalCount,
			IsWeakResults:  isWeak,
			ReferencePoint: refPoint,
			Warnings:       warnings,
		},
		SearchMode: searchMode,
		CacheState: cacheStatus,
	}, nil
}

func (s *serviceImpl) runBranches(
	ctx context.Context,
	filters Filters,
	instant time.Time,
	refPoint dto.SearchReferencePoint,
	poiQuery string,
	wantLive bool,
) branchResults {
	var (
		res branchResults
		wg  sync.WaitGroup
	)

	wg.Add(1)
	async.Go(ctx, "search.branch.cafes", func(taskCtx context.Context) {
		defer wg.Done()
		raw, filtered, err := s.fetchCafesBranch(taskCtx, filters, instant)
		res.rawCafes = raw
		res.filteredCafes = filtered
		res.cafeErr = err
	})

	if poiQuery != "" && s.poi != nil {
		wg.Add(1)
		async.Go(ctx, "search.branch.stored_pois", func(taskCtx context.Context) {
			defer wg.Done()
			pois, failed := s.fetchStoredPOIsBranch(taskCtx, poiQuery, refPoint)
			res.storedPOIs = pois
			res.storedFailed = failed
		})
	}

	if wantLive && s.poi != nil {
		wg.Add(1)
		async.Go(ctx, "search.branch.live_predictions", func(taskCtx context.Context) {
			defer wg.Done()
			preds, session, failed := s.fetchLivePredictionsBranch(taskCtx, poiQuery, refPoint)
			res.livePredictions = preds
			res.liveSession = session
			res.liveFailed = failed
		})
	}

	wg.Wait()
	return res
}

func (s *serviceImpl) fetchCafesBranch(
	ctx context.Context,
	filters Filters,
	instant time.Time,
) ([]dalsearch.CafeSearchRow, []cafeCandidate, error) {
	var allowedMaxStays []string
	if filters.FilterMaxStay != nil {
		allowedMaxStays = AcceptableMaxStayLabels(*filters.FilterMaxStay)
	}
	rows, err := s.repo.SearchCafesInDB(ctx, dalsearch.CafeSearchParams{
		Q:               filters.Q,
		City:            filters.City,
		ViewerID:        filters.ViewerID,
		FilterWifi:      filters.FilterWifi,
		FilterOutlets:   filters.FilterOutlets,
		FilterSeats:     filters.FilterSeats,
		FilterTemp:      filters.FilterTemp,
		FilterCoffee:    filters.FilterCoffee,
		FilterOverall:   filters.FilterOverall,
		AllowedMaxStays: allowedMaxStays,
		OpenNow:         filters.OpenNow,
		Instant:         instant,
		Limit:           config.ProductConfig.Search.DBFetchCap,
	})
	if err != nil {
		return nil, nil, err
	}

	dimWeights := servicestats.DimWeightsFromConfig()
	filtered := make([]cafeCandidate, 0, len(rows))
	for _, r := range rows {
		summary := toCafeSummary(r, dimWeights)
		if MatchesAllFilters(summary, filters, instant) {
			filtered = append(filtered, cafeCandidate{
				summary:       summary,
				googlePlaceID: r.GooglePlaceID,
				applePOIID:    r.ApplePOIID,
			})
		}
	}
	return rows, filtered, nil
}

func (s *serviceImpl) fetchStoredPOIsBranch(
	ctx context.Context,
	q string,
	refPoint dto.SearchReferencePoint,
) ([]poiservice.POI, bool) {
	radius := config.ProductConfig.Search.MaxRadiusKm
	resp, err := s.poi.SearchPOIs(ctx, poiservice.SearchParams{
		Q:   q,
		Lat: refPoint.Lat,
		Lng: refPoint.Lng,
		R:   &radius,
	})
	if err != nil || resp == nil {
		logger.CtxWarnf(ctx, "[service.search] stored POI search failed: err=%v", err)
		return nil, true
	}
	out := make([]poiservice.POI, 0, len(resp.Results))
	for _, hit := range resp.Results {
		out = append(out, hit.POI)
	}
	return out, false
}

func (s *serviceImpl) fetchLivePredictionsBranch(
	ctx context.Context,
	q string,
	refPoint dto.SearchReferencePoint,
) ([]poiservice.PlacePrediction, string, bool) {
	session := uuid.NewString()
	radius := config.ProductConfig.Search.MaxRadiusKm
	resp, err := s.poi.AutocompletePOIs(ctx, poiservice.AutocompleteParams{
		Q:       q,
		Session: session,
		Lat:     refPoint.Lat,
		Lng:     refPoint.Lng,
		R:       &radius,
	})
	if err != nil || resp == nil {
		logger.CtxWarnf(ctx, "[service.search] live POI autocomplete failed: err=%v", err)
		return nil, session, true
	}
	return resp.Predictions, session, false
}

type telemetryFields struct {
	mode        string
	durationMs  int64
	truncated   bool
	poiDegraded bool
	cache       string
}

func emitSearchTelemetry(ctx context.Context, f telemetryFields) {
	logger.CtxInfo(ctx, "search.telemetry",
		zap.String("type", "search.telemetry"),
		zap.Any("search.requests", map[string]string{"mode": f.mode}),
		zap.Int64("search.duration_ms", f.durationMs),
		zap.Bool("search.truncated", f.truncated),
		zap.Int("search.open_now.batches", 0),
		zap.Bool("search.poi_degraded", f.poiDegraded),
		zap.String("search.cache", f.cache),
	)
}

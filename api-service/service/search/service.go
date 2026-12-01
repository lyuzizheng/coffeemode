// Package search implements CoffeeMode's unified search fan-out (own cafes + stored POIs + optional live predictions),
// deduplication, relevance/good_first ranking, versioned in-memory caching, and search.telemetry logging.
package search

import (
	"context"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"coffeemode-api/common/logger"
	"coffeemode-api/config"
	dalsearch "coffeemode-api/dal/search"
	"coffeemode-api/dto"
	"coffeemode-api/integration/poiservice"
	servicecafes "coffeemode-api/service/cafes"
	servicestats "coffeemode-api/service/stats"
	"coffeemode-api/util"
	"coffeemode-api/util/async"
	"coffeemode-api/util/cities"
	"coffeemode-api/util/geo"
	"coffeemode-api/util/hours"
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
	if hasVersion {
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

func assembleItems(br branchResults, refPoint dto.SearchReferencePoint, wantLive bool) []dto.SearchResultItem {
	seenIDs := collectCafeExternalIDs(br.rawCafes)
	items := make([]dto.SearchResultItem, 0, len(br.filteredCafes)+len(br.storedPOIs)+len(br.livePredictions))
	items = appendCafeItems(items, br.filteredCafes, refPoint)
	items = appendStoredPOIItems(items, br.storedPOIs, seenIDs, refPoint)
	if wantLive && !br.liveFailed && isExternalSourceEnabled("google") {
		items = appendLivePredictionItems(items, br.livePredictions, br.liveSession, seenIDs, refPoint)
	}
	return items
}

func collectCafeExternalIDs(cafes []dalsearch.CafeSearchRow) map[string]struct{} {
	ids := make(map[string]struct{}, len(cafes)*2)
	for _, c := range cafes {
		if c.GooglePlaceID != nil && *c.GooglePlaceID != "" {
			ids[*c.GooglePlaceID] = struct{}{}
		}
		if c.ApplePOIID != nil && *c.ApplePOIID != "" {
			ids[*c.ApplePOIID] = struct{}{}
		}
	}
	return ids
}

func appendCafeItems(
	items []dto.SearchResultItem,
	cafes []cafeCandidate,
	refPoint dto.SearchReferencePoint,
) []dto.SearchResultItem {
	for i := range cafes {
		cafe := cafes[i].summary
		lat, lng := cafe.Lat, cafe.Lng
		items = append(items, dto.SearchResultItem{
			ID:               cafe.ID,
			Type:             "cafe",
			Source:           "coffeemode",
			Name:             cafe.Name,
			Address:          cafe.Address,
			Lat:              &lat,
			Lng:              &lng,
			DistanceM:        computeDistanceM(refPoint, lat, lng),
			IsFromCityCenter: refPoint.IsFromCityCenter,
			Cafe:             &cafe,
		})
	}
	return items
}

func appendStoredPOIItems(
	items []dto.SearchResultItem,
	pois []poiservice.POI,
	seenIDs map[string]struct{},
	refPoint dto.SearchReferencePoint,
) []dto.SearchResultItem {
	for i := range pois {
		poi := pois[i]
		if !isExternalSourceEnabled(poi.Source) {
			continue
		}
		if _, dup := seenIDs[poi.PlaceID]; dup {
			continue
		}
		seenIDs[poi.PlaceID] = struct{}{}
		lat, lng := poi.Lat, poi.Lng
		poiCopy := poi
		items = append(items, dto.SearchResultItem{
			ID:               poi.PlaceID,
			Type:             "poi",
			Source:           mapPOISource(poi.Source),
			Name:             poi.Name,
			Address:          poi.Address,
			Lat:              &lat,
			Lng:              &lng,
			DistanceM:        computeDistanceM(refPoint, lat, lng),
			IsFromCityCenter: refPoint.IsFromCityCenter,
			POI:              &poiCopy,
		})
	}
	return items
}

func appendLivePredictionItems(
	items []dto.SearchResultItem,
	predictions []poiservice.PlacePrediction,
	session string,
	seenIDs map[string]struct{},
	refPoint dto.SearchReferencePoint,
) []dto.SearchResultItem {
	for i := range predictions {
		pred := predictions[i]
		if _, dup := seenIDs[pred.PlaceID]; dup {
			continue
		}
		seenIDs[pred.PlaceID] = struct{}{}
		predCopy := pred
		items = append(items, dto.SearchResultItem{
			ID:                pred.PlaceID,
			Type:              "poi",
			Source:            "google",
			Name:              pred.Name,
			Address:           pred.Address,
			Lat:               nil,
			Lng:               nil,
			DistanceM:         pred.DistanceMeters,
			IsFromCityCenter:  refPoint.IsFromCityCenter,
			Prediction:        &predCopy,
			PredictionSession: session,
		})
	}
	return items
}

func truncateAndSort(items []dto.SearchResultItem, filters Filters) []dto.SearchResultItem {
	filtered := applyMinRelevanceTruncation(items, filters.Q)
	effectiveRanking := filters.Ranking
	if effectiveRanking == "" {
		effectiveRanking = config.ProductConfig.Search.RankingMode
	}
	isGoodFirst := effectiveRanking == "good_first"

	sort.SliceStable(filtered, func(i, j int) bool {
		return compareSearchItems(filtered[i], filtered[j], filters.Q, isGoodFirst)
	})
	return filtered
}

func applyMinRelevanceTruncation(items []dto.SearchResultItem, q string) []dto.SearchResultItem {
	if strings.TrimSpace(q) == "" {
		return items
	}
	minScore := config.ProductConfig.Search.MinRelevanceScore
	hasHigh := false
	for _, it := range items {
		if scoreRelevance(it.Name, q) >= minScore {
			hasHigh = true
			break
		}
	}
	if !hasHigh {
		return items
	}
	kept := make([]dto.SearchResultItem, 0, len(items))
	for _, it := range items {
		if scoreRelevance(it.Name, q) >= minScore {
			kept = append(kept, it)
		}
	}
	return kept
}

func compareSearchItems(a, b dto.SearchResultItem, q string, isGoodFirst bool) bool {
	relA := scoreRelevance(a.Name, q) + goodFirstBoost(isGoodFirst, a.Cafe)
	relB := scoreRelevance(b.Name, q) + goodFirstBoost(isGoodFirst, b.Cafe)
	if relA != relB {
		return relA > relB
	}
	if cmp := compareDistance(a.DistanceM, b.DistanceM); cmp != 0 {
		return cmp < 0
	}
	if a.Name != b.Name {
		return a.Name < b.Name
	}
	return a.ID < b.ID
}

func compareDistance(a, b *float64) int {
	if a != nil && b != nil {
		if *a < *b {
			return -1
		}
		if *a > *b {
			return 1
		}
		return 0
	}
	if a != nil {
		return -1
	}
	if b != nil {
		return 1
	}
	return 0
}

// ResolveReferencePoint computes the geographic anchor from explicit lat/lng, city, or default city.
func ResolveReferencePoint(lat, lng *float64, cityQuery string) dto.SearchReferencePoint {
	if lat != nil && lng != nil && !math.IsNaN(*lat) && !math.IsInf(*lat, 0) &&
		!math.IsNaN(*lng) && !math.IsInf(*lng, 0) {
		la, lo := *lat, *lng
		return dto.SearchReferencePoint{
			Lat:              &la,
			Lng:              &lo,
			IsFromCityCenter: false,
		}
	}
	if cityQuery != "" {
		if c, ok := cities.Find(cityQuery); ok {
			la, lo := c.Lat, c.Lng
			return dto.SearchReferencePoint{
				Lat:              &la,
				Lng:              &lo,
				IsFromCityCenter: true,
				CityID:           c.ID,
				CityName:         c.Name,
			}
		}
		return dto.SearchReferencePoint{Lat: nil, Lng: nil, IsFromCityCenter: false}
	}
	def := cities.Default()
	la, lo := def.Lat, def.Lng
	return dto.SearchReferencePoint{
		Lat:              &la,
		Lng:              &lo,
		IsFromCityCenter: true,
		CityID:           def.ID,
		CityName:         def.Name,
	}
}

func resolvePOIQuery(filters Filters) string {
	if HasWorkFiltersActive(filters) {
		return ""
	}
	trimmed := strings.TrimSpace(filters.Q)
	if len([]rune(trimmed)) < config.ProductConfig.Search.MinPoiQueryLength {
		return ""
	}
	return trimmed
}

func scoreRelevance(name, q string) int {
	trimmed := strings.ToLower(strings.TrimSpace(q))
	if trimmed == "" {
		return 0
	}
	lowerName := strings.ToLower(name)
	w := config.ProductConfig.Search.RelevanceWeights
	if lowerName == trimmed {
		return w.ExactNameMatch
	}
	if strings.HasPrefix(lowerName, trimmed) {
		return w.PrefixMatch
	}
	if strings.Contains(lowerName, trimmed) {
		return w.FuzzyMatch
	}
	return w.SecondaryMatch
}

func goodFirstBoost(enabled bool, cafe *dto.CafeSummary) int {
	if !enabled || cafe == nil {
		return 0
	}
	gf := config.ProductConfig.Search.GoodFirst
	ws := cafe.WorkStats
	if (ws.ExperienceScore != nil && *ws.ExperienceScore >= float64(gf.ExperienceMin)) ||
		(ws.CompositeScore != nil && *ws.CompositeScore >= float64(gf.CompositeMin)) {
		return gf.Boost
	}
	return 0
}

func resolveSuggestionLimit(reqLimit *int) int {
	def := config.ProductConfig.Search.DefaultSuggestionLimit
	maxLim := config.ProductConfig.Search.MaxSuggestionLimit
	limit := def
	if reqLimit != nil {
		limit = *reqLimit
	}
	if limit > maxLim {
		limit = maxLim
	}
	if limit < 0 {
		limit = 0
	}
	return limit
}

func isExternalSourceEnabled(source string) bool {
	ext := config.ProductConfig.Search.ExternalSources
	switch source {
	case "google":
		return ext.Google
	case "apple":
		return ext.Apple
	default:
		return true
	}
}

func mapPOISource(source string) string {
	switch source {
	case "google":
		return "google"
	case "apple":
		return "apple"
	default:
		return "stored_poi"
	}
}

func computeDistanceM(ref dto.SearchReferencePoint, lat, lng float64) *float64 {
	if ref.Lat == nil || ref.Lng == nil {
		return nil
	}
	d := float64(geo.HaversineDistanceM(*ref.Lat, *ref.Lng, lat, lng))
	return &d
}

func toCafeSummary(row dalsearch.CafeSearchRow, dimWeights servicestats.DimWeights) dto.CafeSummary {
	var wh hours.WeeklyHours
	if len(row.OpeningHours) > 0 {
		_ = util.Unmarshal(row.OpeningHours, &wh) //nolint:errcheck // best-effort decode
	}
	return dto.CafeSummary{
		ID:                  row.ID,
		Name:                row.Name,
		Lat:                 row.Lat,
		Lng:                 row.Lng,
		Address:             row.Address,
		City:                row.City,
		TZ:                  row.TZ,
		OpeningHours:        wh,
		PriceRange:          row.PriceRange,
		WorkStats:           servicestats.CoerceWorkStats(row.WorkStats, dimWeights),
		Cover:               row.Cover,
		MaintainedByService: servicecafes.IsServiceMaintained(row.CreatedBy),
		Visibility:          row.Visibility,
	}
}

func isPOIDegraded(warnings []string) bool {
	return slices.Contains(warnings, "poi_unavailable") || slices.Contains(warnings, "live_poi_unavailable")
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

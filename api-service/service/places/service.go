// Package places implements Places search, autocomplete, details, external POI
// storage, Maps share-link resolution (with Turnstile gate), MapKit token signing,
// and provider reference/proximity verification.
package places

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/config"
	"coffeemode-api/dto"
	"coffeemode-api/integration/mapkit"
	"coffeemode-api/integration/poiservice"
	"coffeemode-api/integration/turnstile"
	"coffeemode-api/util/geo"
	"coffeemode-api/util/validation"
)

const (
	// DefaultSearchRadiusKm is the product default nearby search radius (spec 0001).
	DefaultSearchRadiusKm = 10.0
	// MaxExternalBatchSize is the max external POIs accepted per batch request.
	MaxExternalBatchSize = 50
)

// SearchRequest holds parsed query inputs for GET /api/places/search.
type SearchRequest struct {
	Q           string
	LatProvided bool
	LngProvided bool
	Lat         float64
	Lng         float64
	RProvided   bool
	R           float64
}

// AutocompleteRequest holds parsed query inputs for GET /api/places/autocomplete.
type AutocompleteRequest struct {
	Q           string
	Session     string
	LatProvided bool
	LngProvided bool
	Lat         float64
	Lng         float64
	RProvided   bool
	R           float64
}

// ResolveRequest holds inputs for POST /api/places/resolve.
type ResolveRequest struct {
	MapsShareURL   string
	TurnstileToken string
	RemoteIP       string
}

// Service defines the Places & MapKit business logic contract.
type Service interface {
	Search(ctx context.Context, req SearchRequest) (*dto.POISearchResponse, error)
	Autocomplete(ctx context.Context, req AutocompleteRequest) (*dto.AutocompleteResponse, error)
	Details(ctx context.Context, placeID, session string) (*dto.POI, error)
	StoreExternal(ctx context.Context, pois []dto.POI) (*dto.StoreExternalResponse, error)
	Resolve(ctx context.Context, req ResolveRequest) (*dto.POI, error)
	GetMapKitToken(ctx context.Context) (*dto.MapKitTokenResponse, error)
	VerifyPlaceReference(ctx context.Context, source, placeID string) (*dto.POI, error)
}

type serviceImpl struct {
	poiClient       poiservice.Client
	turnstileClient turnstile.Client
	mapkitClient    mapkit.Client
}

var defaultService Service

// Init initializes the package-level Places service singleton.
func Init(poiClient poiservice.Client, turnstileClient turnstile.Client, mapkitClient mapkit.Client) {
	defaultService = NewService(poiClient, turnstileClient, mapkitClient)
}

// GetService returns the initialized Places Service singleton.
func GetService() Service {
	return defaultService
}

// SetService replaces the package-level Service (intended for unit tests).
func SetService(s Service) {
	defaultService = s
}

// NewService constructs a Places Service with explicit integration dependencies.
func NewService(poiClient poiservice.Client, turnstileClient turnstile.Client, mapkitClient mapkit.Client) Service {
	return &serviceImpl{
		poiClient:       poiClient,
		turnstileClient: turnstileClient,
		mapkitClient:    mapkitClient,
	}
}

func (s *serviceImpl) Search(ctx context.Context, req SearchRequest) (*dto.POISearchResponse, error) {
	q := strings.TrimSpace(req.Q)
	if validation.HasControlChars(q) {
		return nil, errs.NewValidationError("q must not contain control characters")
	}

	hasCoords, err := validateCoords(req.LatProvided, req.LngProvided, req.Lat, req.Lng)
	if err != nil {
		return nil, err
	}
	if q == "" && !hasCoords {
		return nil, errs.NewValidationError("q or lat+lng required")
	}

	clampedR, err := validateAndClampRadius(req.RProvided, req.R)
	if err != nil {
		return nil, err
	}

	params := poiservice.SearchParams{
		Q: q,
		R: &clampedR,
	}
	if hasCoords {
		lat, lng := req.Lat, req.Lng
		params.Lat = &lat
		params.Lng = &lng
	}

	res, err := s.poiClient.SearchPOIs(ctx, params)
	if err != nil {
		return nil, mapPOIError(err)
	}
	return toSearchResponseDTO(res), nil
}

func (s *serviceImpl) Autocomplete(ctx context.Context, req AutocompleteRequest) (*dto.AutocompleteResponse, error) {
	q := strings.TrimSpace(req.Q)
	session := strings.TrimSpace(req.Session)
	if validation.HasControlChars(q) {
		return nil, errs.NewValidationError("q must not contain control characters")
	}

	hasCoords, err := validateCoords(req.LatProvided, req.LngProvided, req.Lat, req.Lng)
	if err != nil {
		return nil, err
	}
	if q == "" {
		return nil, errs.NewValidationError("q is required")
	}
	if !validation.IsValidUUID(session) {
		return nil, errs.NewValidationError("session must be a UUID (Autocomplete session token)")
	}

	clampedR, err := validateAndClampRadius(req.RProvided, req.R)
	if err != nil {
		return nil, err
	}

	params := poiservice.AutocompleteParams{
		Q:       q,
		Session: session,
		R:       &clampedR,
	}
	if hasCoords {
		lat, lng := req.Lat, req.Lng
		params.Lat = &lat
		params.Lng = &lng
	}

	res, err := s.poiClient.AutocompletePOIs(ctx, params)
	if err != nil {
		return nil, mapPOIError(err)
	}
	return toAutocompleteResponseDTO(res), nil
}

func (s *serviceImpl) Details(ctx context.Context, placeID, session string) (*dto.POI, error) {
	pid := strings.TrimSpace(placeID)
	if pid == "" {
		return nil, errs.NewValidationError("place_id is required")
	}
	cleanSession := strings.TrimSpace(session)
	if !validation.IsValidUUID(cleanSession) {
		cleanSession = ""
	}
	res, err := s.poiClient.GetPOI(ctx, pid, cleanSession)
	if err != nil {
		return nil, mapPOIError(err)
	}
	out := toPOIDTO(*res)
	return &out, nil
}

func (s *serviceImpl) StoreExternal(ctx context.Context, pois []dto.POI) (*dto.StoreExternalResponse, error) {
	if len(pois) == 0 {
		return nil, errs.NewValidationError("pois array required")
	}
	if len(pois) > MaxExternalBatchSize {
		return nil, errs.NewValidationError(
			fmt.Sprintf("pois array must contain at most %d items", MaxExternalBatchSize),
		)
	}
	upstream := make([]poiservice.POI, 0, len(pois))
	for _, poi := range pois {
		if poi.Source != "apple" {
			return nil, errs.New(errs.CodeInvalidRequest, "")
		}
		upstream = append(upstream, fromPOIDTO(poi))
	}
	res, err := s.poiClient.StoreExternalPOIs(ctx, upstream)
	if err != nil {
		return nil, mapPOIError(err)
	}
	return toStoreExternalResponseDTO(res), nil
}

func (s *serviceImpl) Resolve(ctx context.Context, req ResolveRequest) (*dto.POI, error) {
	// Bot gate runs before any input checks so missing/forged tokens always yield 403.
	if s.turnstileClient == nil {
		return nil, errs.New(errs.CodeBotVerificationFailed, "bot verification is not configured")
	}
	check := s.turnstileClient.Verify(ctx, req.TurnstileToken, req.RemoteIP, turnstile.ActionPlacesResolve)
	if !check.OK {
		logger.CtxWarn(ctx, "places.resolve bot verification failed",
			zap.String("code", string(errs.CodeBotVerificationFailed)),
			zap.String("turnstile_code", check.Code),
			zap.String("message", check.Message),
		)
		return nil, errs.New(errs.CodeBotVerificationFailed, check.Message)
	}

	trimmedURL := strings.TrimSpace(req.MapsShareURL)
	if trimmedURL == "" {
		return nil, errs.NewValidationError("maps_share_url (string) required")
	}
	if !validation.IsValidMapsURL(trimmedURL) {
		return nil, errs.New(errs.CodeInvalidMapsURL, "only Google Maps and Apple Maps URLs are allowed")
	}

	poi, err := s.poiClient.ResolveMapsURL(ctx, trimmedURL)
	if err != nil {
		return nil, mapPOIError(err)
	}
	out := toPOIDTO(*poi)
	return &out, nil
}

func (s *serviceImpl) GetMapKitToken(ctx context.Context) (*dto.MapKitTokenResponse, error) {
	if s.mapkitClient == nil {
		return nil, errs.New(errs.CodeMapKitNotConfigured, "")
	}
	token, err := s.mapkitClient.GetToken(ctx)
	if err != nil {
		if errors.Is(err, mapkit.ErrNotConfigured) {
			return nil, errs.New(errs.CodeMapKitNotConfigured, "")
		}
		logger.CtxError(ctx, "mapkit token signing failed",
			zap.String("code", string(errs.CodeMapKitTokenError)),
			zap.Error(err),
		)
		return nil, errs.New(errs.CodeMapKitTokenError, "")
	}
	return &dto.MapKitTokenResponse{Token: token}, nil
}

func (s *serviceImpl) VerifyPlaceReference(ctx context.Context, source, placeID string) (*dto.POI, error) {
	poi, err := s.poiClient.VerifyPlaceReference(ctx, source, placeID)
	if err != nil {
		return nil, mapPOIError(err)
	}
	if poi == nil {
		return nil, nil //nolint:nilnil // unverified/non-existent place reference
	}
	out := toPOIDTO(*poi)
	return &out, nil
}

// CheckPlaceProximity binds a verified POI to submitted coordinates using haversine distance
// (matching web/lib/places/place-proximity.ts).
func CheckPlaceProximity(lat, lng float64, poi *dto.POI, maxKm float64) (bool, float64) {
	distanceKm := geo.HaversineKm(lat, lng, poi.Lat, poi.Lng)
	return distanceKm <= maxKm, distanceKm
}

func validateCoords(latProvided, lngProvided bool, lat, lng float64) (bool, error) {
	hasCoords := latProvided && lngProvided && !math.IsNaN(lat) && !math.IsNaN(lng) && !math.IsInf(lat, 0) && !math.IsInf(lng, 0)
	if (latProvided || lngProvided) && !hasCoords {
		return false, errs.NewValidationError("lat/lng must both be numbers")
	}
	if hasCoords && !validation.IsValidLatLng(lat, lng) {
		return false, errs.NewValidationError("lat must be [-90, 90] and lng [-180, 180]")
	}
	return hasCoords, nil
}

func validateAndClampRadius(rProvided bool, r float64) (float64, error) {
	radius := DefaultSearchRadiusKm
	if rProvided {
		radius = r
	}
	if math.IsNaN(radius) || math.IsInf(radius, 0) || radius <= 0 {
		return 0, errs.NewValidationError("r must be a positive number (km)")
	}
	maxR := DefaultSearchRadiusKm
	if config.ProductConfig != nil && config.ProductConfig.Search.MaxRadiusKm > 0 {
		maxR = config.ProductConfig.Search.MaxRadiusKm
	}
	if radius > maxR {
		radius = maxR
	}
	return radius, nil
}

func mapPOIError(err error) error {
	var poiErr *poiservice.Error
	if errors.As(err, &poiErr) {
		return errs.NewWithStatus(errs.CodePOIService, poiErr.Message, poiErr.Status)
	}
	return errs.ErrInternal
}

func toPOIDTO(p poiservice.POI) dto.POI {
	return dto.POI{
		PlaceID:            p.PlaceID,
		Source:             p.Source,
		Name:               p.Name,
		Lat:                p.Lat,
		Lng:                p.Lng,
		Address:            p.Address,
		Types:              p.Types,
		BusinessStatus:     p.BusinessStatus,
		HoursJSON:          p.HoursJSON,
		FetchedAt:          p.FetchedAt,
		ExpiresAt:          p.ExpiresAt,
		NotPersistedReason: p.NotPersistedReason,
	}
}

func fromPOIDTO(p dto.POI) poiservice.POI {
	return poiservice.POI{
		PlaceID:            p.PlaceID,
		Source:             p.Source,
		Name:               p.Name,
		Lat:                p.Lat,
		Lng:                p.Lng,
		Address:            p.Address,
		Types:              p.Types,
		BusinessStatus:     p.BusinessStatus,
		HoursJSON:          p.HoursJSON,
		FetchedAt:          p.FetchedAt,
		ExpiresAt:          p.ExpiresAt,
		NotPersistedReason: p.NotPersistedReason,
	}
}

func toSearchResponseDTO(res *poiservice.POISearchResponse) *dto.POISearchResponse {
	hits := make([]dto.POISearchHit, 0, len(res.Results))
	for _, h := range res.Results {
		hits = append(hits, dto.POISearchHit{
			POI:        toPOIDTO(h.POI),
			DistanceKm: h.DistanceKm,
		})
	}
	return &dto.POISearchResponse{Results: hits}
}

func toAutocompleteResponseDTO(res *poiservice.AutocompleteResponse) *dto.AutocompleteResponse {
	preds := make([]dto.PlacePrediction, 0, len(res.Predictions))
	for _, p := range res.Predictions {
		preds = append(preds, dto.PlacePrediction{
			PlaceID:        p.PlaceID,
			Source:         p.Source,
			Name:           p.Name,
			Address:        p.Address,
			Types:          p.Types,
			DistanceMeters: p.DistanceMeters,
		})
	}
	return &dto.AutocompleteResponse{Predictions: preds}
}

func toStoreExternalResponseDTO(res *poiservice.StoreExternalResponse) *dto.StoreExternalResponse {
	var skipped []dto.SkippedPOI
	if len(res.Skipped) > 0 {
		skipped = make([]dto.SkippedPOI, 0, len(res.Skipped))
		for _, s := range res.Skipped {
			skipped = append(skipped, dto.SkippedPOI{
				Index:  s.Index,
				Reason: s.Reason,
			})
		}
	}
	return &dto.StoreExternalResponse{
		Stored:  res.Stored,
		Skipped: skipped,
	}
}

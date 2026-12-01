// Package poiservice provides the outbound HTTP client for CoffeeMode's
// POI cache Worker (POI_SERVICE_URL / POI_SERVICE_TOKEN).
package poiservice

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/meta"
	"coffeemode-api/config"
	"coffeemode-api/util"
)

const (
	defaultWorkerTimeout = 5 * time.Second
	requestIDHeader      = "x-request-id"
	poiTokenHeader       = "x-poi-service-token" //nolint:gosec // HTTP header name, not a secret
	maxErrorDrainBytes   = 4096
)

// Error represents a sanitized upstream or transport failure from poi-service.
type Error struct {
	Message        string
	Status         int
	UpstreamStatus int
}

// Error implements the error interface.
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

// POI matches web/shared/places/types.ts POI shape.
type POI struct {
	PlaceID            string   `json:"place_id"`
	Source             string   `json:"source"`
	Name               string   `json:"name"`
	Lat                float64  `json:"lat"`
	Lng                float64  `json:"lng"`
	Address            *string  `json:"address"`
	Types              []string `json:"types"`
	BusinessStatus     *string  `json:"business_status"`
	HoursJSON          *string  `json:"hours_json"`
	FetchedAt          string   `json:"fetched_at"`
	ExpiresAt          string   `json:"expires_at,omitempty"`
	NotPersistedReason string   `json:"not_persisted_reason,omitempty"`
}

// POISearchHit extends POI with optional haversine distance in km.
type POISearchHit struct {
	POI
	DistanceKm *float64 `json:"distance_km,omitempty"`
}

// POISearchResponse matches GET /poi/search response shape.
type POISearchResponse struct {
	Results []POISearchHit `json:"results"`
}

// PlacePrediction matches one Autocomplete (New) prediction.
type PlacePrediction struct {
	PlaceID        string   `json:"place_id"`
	Source         string   `json:"source"`
	Name           string   `json:"name"`
	Address        *string  `json:"address"`
	Types          []string `json:"types"`
	DistanceMeters *float64 `json:"distance_meters,omitempty"`
}

// AutocompleteResponse matches GET /poi/autocomplete response shape.
type AutocompleteResponse struct {
	Predictions []PlacePrediction `json:"predictions"`
}

// SkippedPOI describes a non-food external POI skipped by the worker.
type SkippedPOI struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// StoreExternalResponse matches POST /poi/external response shape.
type StoreExternalResponse struct {
	Stored  int          `json:"stored"`
	Skipped []SkippedPOI `json:"skipped,omitempty"`
}

// SearchParams holds query parameters for SearchPOIs.
type SearchParams struct {
	Q   string
	Lat *float64
	Lng *float64
	R   *float64
}

// AutocompleteParams holds query parameters for AutocompletePOIs.
type AutocompleteParams struct {
	Q       string
	Session string
	Lat     *float64
	Lng     *float64
	R       *float64
}

// Client defines outbound HTTP operations against poi-service.
type Client interface {
	SearchPOIs(ctx context.Context, params SearchParams) (*POISearchResponse, error)
	AutocompletePOIs(ctx context.Context, params AutocompleteParams) (*AutocompleteResponse, error)
	GetPOI(ctx context.Context, placeID, session string) (*POI, error)
	StoreExternalPOIs(ctx context.Context, pois []POI) (*StoreExternalResponse, error)
	ResolveMapsURL(ctx context.Context, mapsShareURL string) (*POI, error)
	VerifyPlaceReference(ctx context.Context, source, placeID string) (*POI, error)
}

type httpClient struct {
	baseURL string
	token   string
	client  *http.Client
}

var defaultClient Client

// Init initializes the package-level poi-service client singleton.
func Init(baseURL, token string) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	timeout := workerTimeout()
	defaultClient = NewClient(trimmed, strings.TrimSpace(token), &http.Client{Timeout: timeout})
	if trimmed == "" || strings.TrimSpace(token) == "" {
		logger.CtxWarnf(context.Background(), "[integration.poiservice] POI_SERVICE_URL or POI_SERVICE_TOKEN not configured")
	} else {
		logger.CtxInfof(context.Background(), "[integration.poiservice] initialized: base_url=%s timeout=%s", trimmed, timeout)
	}
}

// GetClient returns the initialized poi-service Client singleton.
func GetClient() Client {
	return defaultClient
}

// SetClient replaces the package-level Client (intended for unit tests).
func SetClient(c Client) {
	defaultClient = c
}

// NewClient constructs a poi-service Client.
func NewClient(baseURL, token string, custom *http.Client) Client {
	hc := custom
	if hc == nil {
		hc = &http.Client{Timeout: workerTimeout()}
	}
	return &httpClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		client:  hc,
	}
}

func workerTimeout() time.Duration {
	if config.ProductConfig != nil && config.ProductConfig.Images.WorkerTimeoutMs > 0 {
		return time.Duration(config.ProductConfig.Images.WorkerTimeoutMs) * time.Millisecond
	}
	return defaultWorkerTimeout
}

func (c *httpClient) SearchPOIs(ctx context.Context, params SearchParams) (*POISearchResponse, error) {
	q := buildSearchQuery(params.Q, params.Lat, params.Lng, params.R)
	path := "/poi/search"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	var out POISearchResponse
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	if out.Results == nil {
		out.Results = []POISearchHit{}
	}
	return &out, nil
}

func (c *httpClient) AutocompletePOIs(ctx context.Context, params AutocompleteParams) (*AutocompleteResponse, error) {
	q := buildSearchQuery(params.Q, params.Lat, params.Lng, params.R)
	q.Set("session", params.Session)
	var out AutocompleteResponse
	if err := c.doJSON(ctx, http.MethodGet, "/poi/autocomplete?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	if out.Predictions == nil {
		out.Predictions = []PlacePrediction{}
	}
	return &out, nil
}

func (c *httpClient) GetPOI(ctx context.Context, placeID, session string) (*POI, error) {
	path := "/poi/" + url.PathEscape(placeID)
	if session != "" {
		path += "?session=" + url.QueryEscape(session)
	}
	var out POI
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *httpClient) StoreExternalPOIs(ctx context.Context, pois []POI) (*StoreExternalResponse, error) {
	payload := struct {
		POIs []POI `json:"pois"`
	}{POIs: pois}
	var out StoreExternalResponse
	if err := c.doJSON(ctx, http.MethodPost, "/poi/external", payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func (c *httpClient) ResolveMapsURL(ctx context.Context, mapsShareURL string) (*POI, error) {
	payload := struct {
		MapsShareURL string `json:"maps_share_url"`
	}{MapsShareURL: mapsShareURL}
	var out POI
	if err := c.doJSON(ctx, http.MethodPost, "/poi/resolve", payload, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// VerifyPlaceReference checks one provider reference against poi-service.
// A 404 or source/place_id mismatch returns (nil, nil); outages return *Error.
func (c *httpClient) VerifyPlaceReference(ctx context.Context, source, placeID string) (*POI, error) {
	poi, err := c.GetPOI(ctx, placeID, "")
	if err != nil {
		var poiErr *Error
		if errors.As(err, &poiErr) && (poiErr.UpstreamStatus == http.StatusNotFound || poiErr.Status == http.StatusNotFound) {
			return nil, nil //nolint:nilnil // 404 means unverified/non-existent place reference, not an outage
		}
		return nil, err
	}
	if poi == nil || poi.PlaceID != placeID || poi.Source != source {
		return nil, nil //nolint:nilnil // mismatched provider/place_id means unverified reference
	}
	return poi, nil
}

func (c *httpClient) doJSON(ctx context.Context, method, path string, body any, target any) error {
	if c.baseURL == "" || c.token == "" {
		return &Error{Message: "POI service unavailable", Status: http.StatusServiceUnavailable}
	}

	reqID := meta.GetRequestID(ctx)
	if reqID == "" {
		reqID = uuid.NewString()
	}

	var bodyReader io.Reader = http.NoBody
	if body != nil {
		raw, err := util.MarshalToBytes(body)
		if err != nil {
			return fmt.Errorf("marshaling poi-service request: %w", err)
		}
		bodyReader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return fmt.Errorf("creating poi-service request: %w", err)
	}
	req.Header.Set(poiTokenHeader, c.token)
	req.Header.Set(requestIDHeader, reqID)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.client.Do(req)
	if err != nil {
		logger.CtxError(ctx, "poi-service transport error",
			zap.String("route", "poi-service"),
			zap.String("request_id", reqID),
			zap.Int("status", http.StatusBadGateway),
			zap.String("code", string(errs.CodeUpstreamError)),
			zap.Error(err),
		)
		return &Error{Message: "POI service unavailable", Status: http.StatusBadGateway}
	}
	defer func() {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxErrorDrainBytes)) //nolint:errcheck // best-effort drain
		if closeErr := resp.Body.Close(); closeErr != nil {
			logger.CtxWarnf(ctx, "[integration.poiservice] closing response body: %v", closeErr)
		}
	}()

	if resp.StatusCode < http.StatusOK || resp.StatusCode >= http.StatusMultipleChoices {
		return classifyUpstreamError(ctx, resp.StatusCode, reqID)
	}

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		logger.CtxError(ctx, "poi-service read error",
			zap.String("route", "poi-service"),
			zap.String("request_id", reqID),
			zap.Int("status", http.StatusBadGateway),
			zap.String("code", string(errs.CodeUpstreamError)),
			zap.Error(err),
		)
		return &Error{Message: "POI service unavailable", Status: http.StatusBadGateway}
	}
	if err := util.Unmarshal(raw, target); err != nil {
		logger.CtxError(ctx, "poi-service decode error",
			zap.String("route", "poi-service"),
			zap.String("request_id", reqID),
			zap.Int("status", http.StatusBadGateway),
			zap.String("code", string(errs.CodeUpstreamError)),
			zap.Error(err),
		)
		return &Error{Message: "POI service unavailable", Status: http.StatusBadGateway}
	}
	return nil
}

func classifyUpstreamError(ctx context.Context, upstreamStatus int, reqID string) *Error {
	effectiveStatus := errs.SanitizePassthroughStatus(upstreamStatus)
	var msg string
	switch effectiveStatus {
	case http.StatusNotFound:
		msg = "POI not found"
	case http.StatusRequestEntityTooLarge:
		msg = "POI request payload too large"
	case http.StatusUnprocessableEntity:
		msg = "POI could not be resolved"
	default:
		msg = "POI service unavailable"
	}

	fields := []zap.Field{
		zap.String("route", "poi-service"),
		zap.String("request_id", reqID),
		zap.Int("upstream_status", upstreamStatus),
		zap.Int("status", effectiveStatus),
		zap.String("message", msg),
	}
	if effectiveStatus >= http.StatusInternalServerError {
		fields = append(fields, zap.String("code", string(errs.CodeUpstreamError)))
	}
	logger.CtxError(ctx, "poi-service upstream error", fields...)

	return &Error{
		Message:        msg,
		Status:         effectiveStatus,
		UpstreamStatus: upstreamStatus,
	}
}

func buildSearchQuery(q string, lat, lng, r *float64) url.Values {
	sp := url.Values{}
	if q != "" {
		sp.Set("q", q)
	}
	if lat != nil {
		sp.Set("lat", strconv.FormatFloat(*lat, 'f', -1, 64))
	}
	if lng != nil {
		sp.Set("lng", strconv.FormatFloat(*lng, 'f', -1, 64))
	}
	if r != nil {
		sp.Set("r", strconv.FormatFloat(*r, 'f', -1, 64))
	}
	return sp
}

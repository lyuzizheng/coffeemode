// Package places implements HTTP handlers for /api/places/* and /api/mapkit-token.
package places

import (
	"bytes"
	"context"
	"math"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	serviceplaces "coffeemode-api/service/places"
	"coffeemode-api/util"
)

// EmptyRequest is a placeholder for handlers that read query/body directly.
type EmptyRequest struct{}

var placesSvc serviceplaces.Service

// SetService injects a places Service (intended for unit tests).
func SetService(svc serviceplaces.Service) {
	placesSvc = svc
}

func resolveService() serviceplaces.Service {
	if placesSvc != nil {
		return placesSvc
	}
	return serviceplaces.GetService()
}

// Search handles GET /api/places/search?q&lat&lng&r.
func Search(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.POISearchResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	qa := c.QueryArgs()
	rRaw := string(qa.Peek("r"))
	req := serviceplaces.SearchRequest{
		Q:           string(qa.Peek("q")),
		LatProvided: qa.Has("lat"),
		LngProvided: qa.Has("lng"),
		Lat:         parseQueryFloatOrNaN(qa.Peek("lat")),
		Lng:         parseQueryFloatOrNaN(qa.Peek("lng")),
		RProvided:   rRaw != "",
		R:           parseQueryFloatOrNaN([]byte(rRaw)),
	}
	return svc.Search(ctx, req)
}

// Autocomplete handles GET /api/places/autocomplete?q&lat&lng&r&session.
func Autocomplete(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.AutocompleteResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	qa := c.QueryArgs()
	rRaw := string(qa.Peek("r"))
	req := serviceplaces.AutocompleteRequest{
		Q:           string(qa.Peek("q")),
		Session:     string(qa.Peek("session")),
		LatProvided: qa.Has("lat"),
		LngProvided: qa.Has("lng"),
		Lat:         parseQueryFloatOrNaN(qa.Peek("lat")),
		Lng:         parseQueryFloatOrNaN(qa.Peek("lng")),
		RProvided:   rRaw != "",
		R:           parseQueryFloatOrNaN([]byte(rRaw)),
	}
	return svc.Autocomplete(ctx, req)
}

// Details handles GET /api/places/details?place_id&session.
func Details(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.POI, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	qa := c.QueryArgs()
	return svc.Details(ctx, string(qa.Peek("place_id")), string(qa.Peek("session")))
}

// StoreExternal handles POST /api/places/external.
func StoreExternal(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.StoreExternalResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	bodyBytes, err := c.Body()
	if err != nil {
		return nil, errs.ErrInvalidBody
	}
	raw := bytes.TrimSpace(bodyBytes)
	if len(raw) == 0 {
		return nil, errs.ErrInvalidBody
	}
	var payload dto.StoreExternalRequest
	if err := util.Unmarshal(raw, &payload); err != nil {
		return nil, errs.ErrInvalidBody
	}
	return svc.StoreExternal(ctx, payload.POIs)
}

// Resolve handles POST /api/places/resolve.
func Resolve(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.POI, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	bodyBytes, err := c.Body()
	if err != nil {
		return nil, errs.ErrInvalidBody
	}
	raw := bytes.TrimSpace(bodyBytes)
	if len(raw) == 0 {
		return nil, errs.ErrInvalidBody
	}
	anyVal, err := util.UnmarshalToInterface(raw)
	if err != nil {
		return nil, errs.ErrInvalidBody
	}
	bodyMap, ok := anyVal.(map[string]any)
	if !ok || bodyMap == nil {
		return nil, errs.NewValidationError("invalid JSON body")
	}

	turnstileToken := stringField(bodyMap, "cf-turnstile-response")
	mapsShareURL := stringField(bodyMap, "maps_share_url")

	remoteIP := ""
	if xff := strings.TrimSpace(string(c.GetHeader("x-forwarded-for"))); xff != "" {
		remoteIP = strings.TrimSpace(strings.Split(xff, ",")[0])
	}

	return svc.Resolve(ctx, serviceplaces.ResolveRequest{
		MapsShareURL:   mapsShareURL,
		TurnstileToken: turnstileToken,
		RemoteIP:       remoteIP,
	})
}

// MapKitToken handles GET /api/mapkit-token.
func MapKitToken(ctx context.Context, _ *app.RequestContext, _ *EmptyRequest) (*dto.MapKitTokenResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	return svc.GetMapKitToken(ctx)
}

func parseQueryFloatOrNaN(raw []byte) float64 {
	s := strings.TrimSpace(string(raw))
	if s == "" {
		return math.NaN()
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return math.NaN()
	}
	return v
}

func stringField(m map[string]any, key string) string {
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

// Package cafes implements HTTP handlers for /api/cafes/*.
package cafes

import (
	"bytes"
	"context"
	"math"
	"strconv"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	servicecafes "coffeemode-api/service/cafes"
	"coffeemode-api/util"
)

// EmptyRequest is a placeholder for handlers that read query/path/body directly.
type EmptyRequest struct{}

var cafesSvc servicecafes.Service

// SetService injects a cafes Service (intended for unit tests).
func SetService(svc servicecafes.Service) {
	cafesSvc = svc
}

func resolveService() servicecafes.Service {
	if cafesSvc != nil {
		return cafesSvc
	}
	return servicecafes.GetService()
}

// ListNearby handles GET /api/cafes?lat=&lng=&radius_km=&limit=.
func ListNearby(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.ListCafesResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	qa := c.QueryArgs()
	req := servicecafes.ListNearbyRequest{
		LatProvided:    qa.Has("lat"),
		LngProvided:    qa.Has("lng"),
		Lat:            parseQueryFloatOrNaN(qa.Peek("lat")),
		Lng:            parseQueryFloatOrNaN(qa.Peek("lng")),
		RadiusProvided: qa.Has("radius_km"),
		RadiusKm:       parseQueryFloatOrNaN(qa.Peek("radius_km")),
		LimitProvided:  qa.Has("limit"),
		LimitRaw:       string(qa.Peek("limit")),
		ViewerID:       optionalUserID(ctx, c),
	}
	return svc.ListNearby(ctx, req)
}

// Create handles POST /api/cafes (returns 201 via WrapCreatedHandler).
func Create(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.CreateCafeResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	userID := optionalUserID(ctx, c)
	if userID == "" {
		return nil, errs.ErrUnauthorized
	}

	bodyVal, err := readRequiredJSONBody(c)
	if err != nil {
		return nil, err
	}
	input, err := servicecafes.ParseCreateCafeBody(bodyVal)
	if err != nil {
		return nil, err
	}
	return svc.Create(ctx, userID, input)
}

// GetDetail handles GET /api/cafes/:id.
func GetDetail(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.PublicCafeDetail, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	return svc.GetDetail(ctx, c.Param("id"), optionalUserID(ctx, c))
}

// Delete handles DELETE /api/cafes/:id with optional JSON body { "confirm": true }.
func Delete(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.DeleteCafeResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	userID := optionalUserID(ctx, c)
	if userID == "" {
		return nil, errs.ErrUnauthorized
	}

	confirm, err := parseOptionalConfirmBody(c)
	if err != nil {
		return nil, err
	}
	return svc.Delete(ctx, c.Param("id"), userID, confirm)
}

// Recovery handles GET /api/cafes/:id/recovery.
func Recovery(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.ListCafesResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	return svc.GetRecovery(ctx, c.Param("id"), optionalUserID(ctx, c))
}

// SetVisibility handles PATCH /api/cafes/:id/visibility.
func SetVisibility(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.SetCafeVisibilityResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}

	userID := optionalUserID(ctx, c)
	if userID == "" {
		return nil, errs.ErrUnauthorized
	}

	bodyVal, err := readRequiredJSONBody(c)
	if err != nil {
		return nil, err
	}
	bodyMap, ok := bodyVal.(map[string]any)
	if !ok || bodyMap == nil {
		return nil, errs.NewValidationError("visibility must be 'public' or 'private'")
	}
	visibility, ok := bodyMap["visibility"].(string)
	if !ok {
		return nil, errs.NewValidationError("visibility must be 'public' or 'private'")
	}
	return svc.SetVisibility(ctx, c.Param("id"), userID, visibility)
}

// Sitemap handles GET /api/cafes/sitemap.
func Sitemap(ctx context.Context, _ *app.RequestContext, _ *EmptyRequest) (*dto.CafeSitemapResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	return svc.ListSitemap(ctx)
}

func optionalUserID(ctx context.Context, c *app.RequestContext) string {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil {
		authCtx = util.GetAuthContext(ctx)
	}
	if authCtx == nil {
		return ""
	}
	return authCtx.UserID
}

func readRequiredJSONBody(c *app.RequestContext) (any, error) {
	bodyBytes, err := c.Body()
	if err != nil {
		return nil, errs.ErrInvalidBody
	}
	raw := bytes.TrimSpace(bodyBytes)
	if len(raw) == 0 {
		return nil, errs.ErrInvalidBody
	}
	val, err := util.UnmarshalToInterface(raw)
	if err != nil {
		return nil, errs.ErrInvalidBody
	}
	return val, nil
}

func parseOptionalConfirmBody(c *app.RequestContext) (bool, error) {
	bodyBytes, err := c.Body()
	if err != nil {
		return false, errs.ErrInvalidBody
	}
	raw := bytes.TrimSpace(bodyBytes)
	if len(raw) == 0 {
		return false, nil
	}
	val, err := util.UnmarshalToInterface(raw)
	if err != nil {
		return false, errs.ErrInvalidBody
	}
	bodyMap, ok := val.(map[string]any)
	if !ok || bodyMap == nil {
		return false, nil
	}
	confirm, ok := bodyMap["confirm"].(bool)
	return ok && confirm, nil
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

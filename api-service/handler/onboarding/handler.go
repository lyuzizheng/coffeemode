// Package onboarding provides Hertz HTTP handlers for /api/onboarding/* endpoints.
package onboarding

import (
	"context"
	"math"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	serviceonboarding "coffeemode-api/service/onboarding"
	"coffeemode-api/util"
)

// EmptyRequest is used when handlers parse the JSON body directly for exact validation parity.
type EmptyRequest struct{}

// Locate handles POST /api/onboarding/locate.
func Locate(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.OnboardingLocateResponse, error) {
	var body map[string]any
	if err := util.Unmarshal(c.Request.Body(), &body); err != nil || body == nil {
		return nil, errs.New(errs.CodeInvalidBody, "")
	}
	lat, latOK := body["lat"].(float64)
	lng, lngOK := body["lng"].(float64)
	if !latOK || !lngOK || math.IsNaN(lat) || math.IsInf(lat, 0) ||
		math.IsNaN(lng) || math.IsInf(lng, 0) ||
		math.Abs(lat) > 90 || math.Abs(lng) > 180 {
		return nil, errs.New(errs.CodeInvalidLocation, "")
	}

	userID := ""
	if authCtx := util.CtxGetAuthContext(c); authCtx != nil {
		userID = authCtx.UserID
	}

	coords := dto.Coordinates{Lat: lat, Lng: lng}
	return handlercore.HandleServiceCallWithReq(ctx, "onboarding.Locate", &coords, func(ctx context.Context, pt *dto.Coordinates) (*dto.OnboardingLocateResponse, error) {
		return serviceonboarding.GetService().Locate(ctx, userID, pt.Lat, pt.Lng)
	})
}

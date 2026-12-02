// Package navigations provides Hertz HTTP handlers for /api/navigations endpoints.
package navigations

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	servicenav "coffeemode-api/service/navigations"
	"coffeemode-api/util"
	"coffeemode-api/util/validation"
)

// EmptyRequest is used when handlers read path/body directly for exact validation parity.
type EmptyRequest struct{}

// Record handles POST /api/navigations.
func Record(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.RecordedNavigation, error) {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil || authCtx.UserID == "" {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	var body map[string]any
	if err := util.Unmarshal(c.Request.Body(), &body); err != nil || body == nil {
		return nil, errs.New(errs.CodeInvalidBody, "invalid JSON body")
	}
	cafeID, ok := body["cafe_id"].(string)
	if !ok {
		return nil, errs.New(errs.CodeInvalidRequest, "cafe_id (UUID string) required")
	}
	return handlercore.HandleServiceCallWithReq(ctx, "navigations.Record", &cafeID, func(ctx context.Context, id *string) (*dto.RecordedNavigation, error) {
		return servicenav.GetService().Record(ctx, authCtx.UserID, *id)
	})
}

// NextPrompt handles GET /api/navigations/prompt.
func NextPrompt(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.NavPromptResponse, error) {
	userID := ""
	if authCtx := util.CtxGetAuthContext(c); authCtx != nil {
		userID = authCtx.UserID
	}
	return handlercore.HandleServiceCallWithReq(ctx, "navigations.NextPrompt", &userID, func(ctx context.Context, uid *string) (*dto.NavPromptResponse, error) {
		return servicenav.GetService().NextPrompt(ctx, *uid)
	})
}

// Resolve handles POST /api/navigations/:id/resolve.
func Resolve(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.ResolveNavigationResponse, error) {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil || authCtx.UserID == "" {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	navID := c.Param("id")
	if !validation.IsValidUUID(navID) {
		return nil, errs.New(errs.CodeInvalidRequest, "navigation id must be a UUID")
	}
	var body map[string]any
	if err := util.Unmarshal(c.Request.Body(), &body); err != nil || body == nil {
		return nil, errs.New(errs.CodeInvalidBody, "invalid JSON body")
	}
	outcome, ok := body["outcome"].(string)
	if !ok {
		return nil, errs.New(errs.CodeInvalidRequest, "outcome must be one of: visited, wont_go, not_yet")
	}
	return handlercore.HandleServiceCallWithReq(ctx, "navigations.Resolve", &outcome, func(ctx context.Context, out *string) (*dto.ResolveNavigationResponse, error) {
		return servicenav.GetService().Resolve(ctx, authCtx.UserID, navID, *out)
	})
}

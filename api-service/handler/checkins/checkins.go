// Package checkins implements HTTP handlers for /api/checkins/* and /api/cafes/:id/checkins.
package checkins

import (
	"bytes"
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/response"
	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	servicecheckins "coffeemode-api/service/checkins"
	"coffeemode-api/util"
)

// EmptyRequest is a placeholder for handlers that read query/path/body directly.
type EmptyRequest struct{}

var checkinsSvc servicecheckins.Service

// SetService injects a checkins Service (intended for unit tests).
func SetService(svc servicecheckins.Service) {
	checkinsSvc = svc
}

func resolveService() servicecheckins.Service {
	if checkinsSvc != nil {
		return checkinsSvc
	}
	return servicecheckins.GetService()
}

// Create handles POST /api/checkins, returning 201 Created on fresh insert
// or 200 OK on an idempotency-key replay (DG61).
func Create(ctx context.Context, c *app.RequestContext) {
	svc := resolveService()
	if svc == nil {
		writeHandlerError(ctx, c, errs.ErrInternal)
		return
	}

	userID := optionalUserID(ctx, c)
	if userID == "" {
		writeHandlerError(ctx, c, errs.ErrUnauthorized)
		return
	}

	bodyVal, err := readRequiredJSONBody(c)
	if err != nil {
		writeHandlerError(ctx, c, err)
		return
	}
	input, err := servicecheckins.ParseCreateCheckInBody(bodyVal)
	if err != nil {
		writeHandlerError(ctx, c, err)
		return
	}

	res, err := svc.Create(ctx, userID, input)
	if err != nil {
		writeHandlerError(ctx, c, err)
		return
	}

	status := http.StatusCreated
	if res.Deduped {
		status = http.StatusOK
	}
	response.WriteJSON(c, status, dto.CreateCheckInResponse{CheckinID: res.CheckinID})
}

// GetLast handles GET /api/checkins/last?cafe_id=<uuid>.
func GetLast(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.LastCheckInResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	userID := optionalUserID(ctx, c)
	if userID == "" {
		return nil, errs.ErrUnauthorized
	}
	cafeID := string(c.QueryArgs().Peek("cafe_id"))
	return svc.GetLastForCafe(ctx, userID, cafeID)
}

// Update handles PATCH /api/checkins/:id.
func Update(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.CheckInMutationResponse, error) {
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
	patch, err := servicecheckins.ParseUpdateCheckInBody(bodyVal)
	if err != nil {
		return nil, err
	}
	return svc.Update(ctx, userID, c.Param("id"), patch)
}

// Delete handles DELETE /api/checkins/:id.
func Delete(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.CheckInMutationResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	userID := optionalUserID(ctx, c)
	if userID == "" {
		return nil, errs.ErrUnauthorized
	}
	return svc.SoftDelete(ctx, userID, c.Param("id"))
}

// ToggleLike handles POST /api/checkins/:id/like.
func ToggleLike(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.ToggleCheckInLikeResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	userID := optionalUserID(ctx, c)
	if userID == "" {
		return nil, errs.ErrUnauthorized
	}
	return svc.ToggleLike(ctx, userID, c.Param("id"))
}

// ListForCafe handles GET /api/cafes/:id/checkins?mode=&cursor=.
func ListForCafe(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.CheckInFeedPage, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	qa := c.QueryArgs()
	mode := dto.CheckInFeedMode(string(qa.Peek("mode")))
	if mode == "" {
		mode = dto.CheckInFeedModeNewest
	}
	cursor := string(qa.Peek("cursor"))
	return svc.ListPublicFeed(ctx, c.Param("id"), mode, cursor, optionalUserID(ctx, c))
}

func writeHandlerError(ctx context.Context, c *app.RequestContext, err error) {
	mapped := handlercore.MapServiceError(err)
	apiErr := errs.APIErrorOf(mapped)
	if apiErr == nil {
		apiErr = errs.ErrInternal
	}
	if apiErr.HTTPStatus >= http.StatusInternalServerError {
		logger.CtxErrorf(ctx, "[handler.checkins] server error: path=%s code=%s status=%d err=%v",
			c.Path(), apiErr.Code, apiErr.HTTPStatus, err)
	} else {
		logger.CtxWarnf(ctx, "[handler.checkins] client error: path=%s code=%s status=%d msg=%s",
			c.Path(), apiErr.Code, apiErr.HTTPStatus, apiErr.Message)
	}
	response.WriteError(ctx, c, apiErr)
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

// Package profile provides Hertz HTTP handlers for /api/profile* endpoints.
package profile

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/response"
	"coffeemode-api/config"
	"coffeemode-api/dto"
	handlercore "coffeemode-api/handler"
	"coffeemode-api/middleware"
	serviceprofile "coffeemode-api/service/profile"
	"coffeemode-api/util"
)

// EmptyRequest is used for handlers that parse query/body directly.
type EmptyRequest struct{}

// Get handles GET /api/profile.
func Get(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.GetProfileResponse, error) {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil || authCtx.UserID == "" {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	return handlercore.HandleServiceCallWithReq(ctx, "profile.Get", &authCtx.UserID, func(ctx context.Context, uid *string) (*dto.GetProfileResponse, error) {
		return serviceprofile.GetService().GetProfile(ctx, *uid)
	})
}

// Update handles PATCH /api/profile.
func Update(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.UpdateProfileResponse, error) {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil || authCtx.UserID == "" {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	var body map[string]any
	if err := util.Unmarshal(c.Request.Body(), &body); err != nil || body == nil {
		return nil, errs.New(errs.CodeInvalidBody, "")
	}
	patch, err := serviceprofile.ParseProfilePatch(body)
	if err != nil {
		return nil, err
	}
	return handlercore.HandleServiceCallWithReq(ctx, "profile.Update", &patch, func(ctx context.Context, p *serviceprofile.PatchInput) (*dto.UpdateProfileResponse, error) {
		return serviceprofile.GetService().UpdateProfile(ctx, authCtx.UserID, *p)
	})
}

// Delete handles DELETE /api/profile, expiring session & viewer cookies on success.
func Delete(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.DeleteAccountResponse, error) {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil || authCtx.UserID == "" {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	resp, err := handlercore.HandleServiceCallWithReq(ctx, "profile.Delete", &authCtx.UserID, func(ctx context.Context, uid *string) (*dto.DeleteAccountResponse, error) {
		return serviceprofile.GetService().DeleteAccount(ctx, *uid)
	})
	if err != nil {
		return nil, err
	}
	middleware.ExpireSessionCookies(c)
	return resp, nil
}

// ListCafes handles GET /api/profile/cafes.
func ListCafes(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.UserCafesPage, error) {
	return listProfilePage(ctx, c, "profile.ListCafes", serviceprofile.GetService().ListCafes)
}

// ListCheckIns handles GET /api/profile/checkins.
func ListCheckIns(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.UserCheckInsPage, error) {
	return listProfilePage(ctx, c, "profile.ListCheckIns", serviceprofile.GetService().ListCheckIns)
}

func listProfilePage[Resp any](
	ctx context.Context,
	c *app.RequestContext,
	op string,
	fetch func(ctx context.Context, userID string, limit int, cursor string) (*Resp, error),
) (*Resp, error) {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil || authCtx.UserID == "" {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	limit, err := parseProfileLimitQuery(c)
	if err != nil {
		return nil, err
	}
	cursor := strings.TrimSpace(string(c.QueryArgs().Peek("cursor")))
	return handlercore.HandleServiceCallWithReq(ctx, op, &authCtx.UserID, func(ctx context.Context, uid *string) (*Resp, error) {
		return fetch(ctx, *uid, limit, cursor)
	})
}

// Export handles GET /api/profile/export with Content-Disposition: attachment and Cache-Control: no-store.
func Export(ctx context.Context, c *app.RequestContext) {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil || authCtx.UserID == "" {
		response.WriteError(ctx, c, errs.New(errs.CodeUnauthorized, ""))
		return
	}
	bundle, err := serviceprofile.GetService().GetExport(ctx, authCtx.UserID)
	if err != nil {
		mapped := handlercore.MapServiceError(err)
		apiErr := errs.APIErrorOf(mapped)
		if apiErr == nil {
			apiErr = errs.ErrInternal
		}
		logger.CtxErrorf(ctx, "[handler.profile.Export] failed: err=%v", err)
		response.WriteError(ctx, c, apiErr)
		return
	}
	body, err := util.MarshalIndent(bundle, "", "  ")
	if err != nil {
		logger.CtxErrorf(ctx, "[handler.profile.Export] marshal failed: err=%v", err)
		response.WriteError(ctx, c, errs.ErrInternal)
		return
	}
	filename := fmt.Sprintf("cafemood-export-%s.json", time.Now().UTC().Format("2006-01-02"))
	c.Response.Header.Set("Content-Type", "application/json; charset=utf-8")
	c.Response.Header.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Response.Header.Set("Cache-Control", "no-store")
	c.Data(http.StatusOK, "application/json; charset=utf-8", body)
}

// UpdateIdentity handles PATCH /api/profile/identity.
func UpdateIdentity(
	ctx context.Context,
	c *app.RequestContext,
	_ *EmptyRequest,
) (*dto.ProfileIdentityResponse, error) {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil || authCtx.UserID == "" {
		return nil, errs.New(errs.CodeUnauthorized, "")
	}
	var body map[string]any
	if err := util.Unmarshal(c.Request.Body(), &body); err != nil || body == nil {
		return nil, errs.New(errs.CodeInvalidBody, "invalid JSON body")
	}
	showVal, exists := body["showPublicIdentity"]
	showBool, ok := showVal.(bool)
	if !exists || !ok {
		return nil, errs.New(errs.CodeInvalidRequest, "showPublicIdentity (boolean) required")
	}
	var handlePtr *string
	if rawHandle, hasHandle := body["publicHandle"]; hasHandle {
		s, isStr := rawHandle.(string)
		if !isStr {
			return nil, errs.New(errs.CodeInvalidRequest, "publicHandle must be a string")
		}
		handlePtr = &s
	}
	input := serviceprofile.IdentityInput{
		ShowPublicIdentity: showBool,
		PublicHandle:       handlePtr,
	}
	return handlercore.HandleServiceCallWithReq(ctx, "profile.UpdateIdentity", &input, func(ctx context.Context, in *serviceprofile.IdentityInput) (*dto.ProfileIdentityResponse, error) {
		return serviceprofile.GetService().UpdateIdentity(ctx, authCtx.UserID, *in)
	})
}

func parseProfileLimitQuery(c *app.RequestContext) (int, error) {
	raw := strings.TrimSpace(string(c.QueryArgs().Peek("limit")))
	if raw == "" {
		return config.ProductConfig.Profile.ListPageSize, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 0, errs.New(errs.CodeInvalidLimit, "")
	}
	maxLimit := config.ProductConfig.Profile.ListLimitMax
	if n > maxLimit {
		return maxLimit, nil
	}
	return n, nil
}

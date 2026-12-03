package system

import (
	"context"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/config"
	"coffeemode-api/dto"
	"coffeemode-api/middleware"
	serviceauth "coffeemode-api/service/auth"
	"coffeemode-api/util"
)

var (
	authSvcOverride  serviceauth.Service
	betaEnabledFnVar func() bool
)

// SetAuthService overrides the auth service used by GET /api/session (intended for tests).
func SetAuthService(svc serviceauth.Service) {
	authSvcOverride = svc
}

// SetBetaEnabledFunc overrides config.IsBetaEnabled for GET /api/session (intended for tests).
func SetBetaEnabledFunc(fn func() bool) {
	betaEnabledFnVar = fn
}

func resolveAuthService() serviceauth.Service {
	if authSvcOverride != nil {
		return authSvcOverride
	}
	return serviceauth.GetService()
}

func isBetaEnabled() bool {
	if betaEnabledFnVar != nil {
		return betaEnabledFnVar()
	}
	return config.IsBetaEnabled()
}

// Session handles GET /api/session for thin-SSR session and closed-beta status checks.
// Intentionally mounted WITHOUT BetaGateMiddleware because it reports beta status directly.
func Session(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.SessionResponse, error) {
	svc := resolveAuthService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	authCtx := util.CtxGetAuthContext(c)
	resp, err := svc.InspectSession(ctx, authCtx, isBetaEnabled())
	if err != nil {
		return nil, err
	}

	c.Header("Cache-Control", "no-store, private")
	c.Header("Vary", "Cookie")
	if resp.BetaReason == dto.BetaReasonNotAllowlisted {
		middleware.ExpireSessionCookies(c)
	} else if authCtx != nil && authCtx.SessionRefreshed {
		middleware.RefreshSessionCookie(c, authCtx.CookieName, authCtx.CookieValue)
	}
	return resp, nil
}

// DeleteSession handles DELETE /api/session as the fallback local session revocation
// path when auth-service is unreachable during sign-out.
func DeleteSession(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.SessionDeleteResponse, error) {
	svc := resolveAuthService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	if rawToken := middleware.ExtractSessionCookie(c); rawToken != "" {
		if err := svc.DeleteSession(ctx, rawToken); err != nil {
			return nil, err
		}
	}
	c.Header("Cache-Control", "no-store, private")
	c.Header("Vary", "Cookie")
	middleware.ExpireSessionCookies(c)
	return &dto.SessionDeleteResponse{OK: true}, nil
}

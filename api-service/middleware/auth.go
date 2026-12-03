package middleware

import (
	"context"
	"errors"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/response"
	serviceauth "coffeemode-api/service/auth"
	"coffeemode-api/util"
)

const (
	// SessionCookieName is Better Auth's HTTP session cookie name.
	SessionCookieName = "cm_auth.session_token"
	// SecureSessionCookieName is Better Auth's HTTPS session cookie name.
	SecureSessionCookieName = "__Secure-cm_auth.session_token"
	// ViewerCookieName is the non-authoritative viewer cache-tag cookie.
	ViewerCookieName = "cm_viewer"
)

// ExtractSessionCookieWithName reads Better Auth's session cookie name and value from the request,
// checking __Secure-cm_auth.session_token first and falling back to cm_auth.session_token.
func ExtractSessionCookieWithName(c *app.RequestContext) (string, string) {
	if c == nil {
		return "", ""
	}
	if raw := strings.TrimSpace(string(c.Cookie(SecureSessionCookieName))); raw != "" {
		return SecureSessionCookieName, raw
	}
	if raw := strings.TrimSpace(string(c.Cookie(SessionCookieName))); raw != "" {
		return SessionCookieName, raw
	}
	return "", ""
}

// ExtractSessionCookie reads Better Auth's session cookie value from the request,
// checking __Secure-cm_auth.session_token first and falling back to cm_auth.session_token.
func ExtractSessionCookie(c *app.RequestContext) string {
	_, raw := ExtractSessionCookieWithName(c)
	return raw
}

// AuthMiddleware verifies the Better Auth session cookie via the default auth service.
// Unauthenticated or invalid requests receive 401 unauthorized and are aborted.
func AuthMiddleware() app.HandlerFunc {
	return NewAuthMiddleware(nil)
}

// NewAuthMiddleware creates a strict auth middleware backed by svc (or serviceauth.GetService() if nil).
func NewAuthMiddleware(svc serviceauth.Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		activeSvc := svc
		if activeSvc == nil {
			activeSvc = serviceauth.GetService()
		}
		if activeSvc == nil {
			logger.CtxErrorf(ctx, "[AuthMiddleware] auth service is not initialized")
			response.WriteError(ctx, c, errs.New(errs.CodeUnauthorized, ""))
			c.Abort()
			return
		}

		cookieName, rawToken := ExtractSessionCookieWithName(c)
		if rawToken == "" {
			response.WriteError(ctx, c, errs.New(errs.CodeUnauthorized, ""))
			c.Abort()
			return
		}

		authCtx, err := activeSvc.ResolveSession(ctx, rawToken)
		if err != nil {
			if !errors.Is(err, serviceauth.ErrSessionNotFound) {
				logger.CtxErrorf(ctx, "[AuthMiddleware] session verification failed: %v", err)
			}
			response.WriteError(ctx, c, errs.New(errs.CodeUnauthorized, ""))
			c.Abort()
			return
		}
		if authCtx == nil || authCtx.UserID == "" {
			response.WriteError(ctx, c, errs.New(errs.CodeUnauthorized, ""))
			c.Abort()
			return
		}

		authCtx.CookieName = cookieName
		authCtx.CookieValue = rawToken
		util.CtxSetAuthContext(c, authCtx)
		ctx = util.WithAuthContext(ctx, authCtx)
		c.Next(ctx)
	}
}

// OptionalAuthMiddleware resolves the Better Auth session cookie if present and
// populates AuthContext. Missing cookies or transient DB errors degrade gracefully
// to an anonymous request (nil AuthContext), matching web/lib/auth/get-user.ts.
func OptionalAuthMiddleware() app.HandlerFunc {
	return NewOptionalAuthMiddleware(nil)
}

// NewOptionalAuthMiddleware creates an optional auth middleware backed by svc
// (or serviceauth.GetService() if nil).
func NewOptionalAuthMiddleware(svc serviceauth.Service) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		activeSvc := svc
		if activeSvc == nil {
			activeSvc = serviceauth.GetService()
		}
		if activeSvc == nil {
			c.Next(ctx)
			return
		}

		cookieName, rawToken := ExtractSessionCookieWithName(c)
		if rawToken == "" {
			c.Next(ctx)
			return
		}

		authCtx, err := activeSvc.ResolveSession(ctx, rawToken)
		if err != nil {
			if !errors.Is(err, serviceauth.ErrSessionNotFound) {
				logger.CtxWarnf(ctx, "[OptionalAuthMiddleware] degrading to anonymous on session lookup error: %v", err)
			}
			c.Next(ctx)
			return
		}
		if authCtx != nil && authCtx.UserID != "" {
			authCtx.CookieName = cookieName
			authCtx.CookieValue = rawToken
			util.CtxSetAuthContext(c, authCtx)
			ctx = util.WithAuthContext(ctx, authCtx)
		}
		c.Next(ctx)
	}
}

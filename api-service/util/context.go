package util

import (
	"context"
	"errors"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
)

// AuthContext holds the authenticated caller identity resolved by auth middleware.
type AuthContext struct {
	UserID           string
	Email            string
	Name             string
	Image            string
	SessionID        string
	Role             string
	Roles            []string
	IsAPIKey         bool
	SessionRefreshed bool
	CookieName       string
	CookieValue      string
}

// Typed private context keys for context.Context (never raw strings).
type contextKey string

const (
	contextKeyAuthContext contextKey = "auth_context"
	contextKeyStartTime   contextKey = "start_time"
)

// RequestContext key constants for Hertz app.RequestContext.Set / Get.
const (
	RequestKeyAuthContext = "cm_auth_context"
	RequestKeyStartTime   = "cm_start_time"
)

// ErrAuthContextNotFound is returned when no authenticated caller is present in context.
var ErrAuthContextNotFound = errors.New("auth context not found")

// WithAuthContext stores AuthContext on a standard context.Context.
func WithAuthContext(ctx context.Context, authCtx *AuthContext) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, contextKeyAuthContext, authCtx)
}

// GetAuthContext retrieves AuthContext from a standard context.Context, or nil if absent.
func GetAuthContext(ctx context.Context) *AuthContext {
	if ctx == nil {
		return nil
	}
	if authCtx, ok := ctx.Value(contextKeyAuthContext).(*AuthContext); ok {
		return authCtx
	}
	return nil
}

// RequireAuthContext retrieves a non-empty AuthContext (with UserID) from ctx.
func RequireAuthContext(ctx context.Context) (*AuthContext, error) {
	authCtx := GetAuthContext(ctx)
	if authCtx == nil || authCtx.UserID == "" {
		return nil, ErrAuthContextNotFound
	}
	return authCtx, nil
}

// CtxSetAuthContext stores AuthContext on Hertz's RequestContext.
func CtxSetAuthContext(c *app.RequestContext, authCtx *AuthContext) {
	if c == nil {
		return
	}
	c.Set(RequestKeyAuthContext, authCtx)
}

// CtxGetAuthContext retrieves AuthContext from Hertz's RequestContext, or nil if absent.
func CtxGetAuthContext(c *app.RequestContext) *AuthContext {
	if c == nil {
		return nil
	}
	if val, exists := c.Get(RequestKeyAuthContext); exists {
		if authCtx, ok := val.(*AuthContext); ok {
			return authCtx
		}
	}
	return nil
}

// WithStartTime stores the request start timestamp on a standard context.Context.
func WithStartTime(ctx context.Context, t time.Time) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, contextKeyStartTime, t)
}

// GetStartTime retrieves the request start timestamp from ctx.
func GetStartTime(ctx context.Context) (time.Time, bool) {
	if ctx == nil {
		return time.Time{}, false
	}
	t, ok := ctx.Value(contextKeyStartTime).(time.Time)
	return t, ok
}

// CtxSetStartTime stores the request start timestamp on Hertz's RequestContext.
func CtxSetStartTime(c *app.RequestContext, t *time.Time) {
	if c == nil {
		return
	}
	c.Set(RequestKeyStartTime, t)
}

// CtxGetStartTime retrieves the request start timestamp from Hertz's RequestContext.
func CtxGetStartTime(c *app.RequestContext) *time.Time {
	if c == nil {
		return nil
	}
	if val, exists := c.Get(RequestKeyStartTime); exists {
		if t, ok := val.(*time.Time); ok {
			return t
		}
	}
	return nil
}

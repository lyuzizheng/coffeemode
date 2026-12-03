package middleware

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"go.uber.org/zap"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/meta"
	"coffeemode-api/common/response"
	"coffeemode-api/config"
	serviceauth "coffeemode-api/service/auth"
	"coffeemode-api/util"
)

// BetaChecker is the minimal interface needed by BetaGateMiddleware to verify allowlist membership.
type BetaChecker interface {
	IsBetaAllowed(ctx context.Context, email string) (bool, error)
}

type betaGateConfig struct {
	exempt    bool
	checker   BetaChecker
	enabledFn func() bool
}

// BetaGateOption customizes BetaGateMiddleware.
type BetaGateOption func(*betaGateConfig)

// WithBetaExempt exempts a route from the closed-beta admission gate
// (only for infra probes and session-establishment routes).
func WithBetaExempt() BetaGateOption {
	return func(cfg *betaGateConfig) {
		cfg.exempt = true
	}
}

// WithBetaChecker injects a custom BetaChecker (intended for unit tests).
func WithBetaChecker(checker BetaChecker) BetaGateOption {
	return func(cfg *betaGateConfig) {
		cfg.checker = checker
	}
}

// WithBetaEnabledFunc overrides the closed-beta enabled check (intended for unit tests).
func WithBetaEnabledFunc(fn func() bool) BetaGateOption {
	return func(cfg *betaGateConfig) {
		cfg.enabledFn = fn
	}
}

// BetaGateMiddleware enforces CoffeeMode's closed-beta allowlist (Spec 0001 §Closed beta).
// When active:
//   - Anonymous callers receive 401 unauthorized.
//   - Authenticated callers not on beta_allowlist receive 403 beta_not_allowed,
//     a structured beta.denied audit log (with truncated SHA-256 email hash),
//     and expired session cookies on the response.
func BetaGateMiddleware(opts ...BetaGateOption) app.HandlerFunc {
	cfg := &betaGateConfig{
		enabledFn: config.IsBetaEnabled,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(cfg)
		}
	}

	return func(ctx context.Context, c *app.RequestContext) {
		if cfg.exempt || !cfg.enabledFn() {
			c.Next(ctx)
			return
		}
		if !enforceBetaAdmission(ctx, c, cfg) {
			return
		}
		c.Next(ctx)
	}
}

func enforceBetaAdmission(ctx context.Context, c *app.RequestContext, cfg *betaGateConfig) bool {
	authCtx := util.CtxGetAuthContext(c)
	if authCtx == nil || authCtx.UserID == "" {
		response.WriteError(ctx, c, errs.New(errs.CodeUnauthorized, ""))
		c.Abort()
		return false
	}

	normalized := serviceauth.NormalizeBetaEmail(authCtx.Email)
	if normalized == "" {
		denyBetaAccess(ctx, c, "", "no_email")
		return false
	}

	checker := resolveBetaChecker(cfg)
	if checker == nil {
		logger.CtxErrorf(ctx, "[BetaGateMiddleware] auth service is not initialized")
		response.WriteError(ctx, c, errs.ErrInternal)
		c.Abort()
		return false
	}

	allowed, err := checker.IsBetaAllowed(ctx, normalized)
	if err != nil {
		writeBetaLookupError(ctx, c, err)
		return false
	}
	if !allowed {
		denyBetaAccess(ctx, c, normalized, "not_allowlisted")
		return false
	}
	return true
}

func resolveBetaChecker(cfg *betaGateConfig) BetaChecker {
	if cfg.checker != nil {
		return cfg.checker
	}
	return serviceauth.GetService()
}

func writeBetaLookupError(ctx context.Context, c *app.RequestContext, err error) {
	logger.CtxErrorf(ctx, "[BetaGateMiddleware] allowlist lookup failed: %v", err)
	if apiErr := errs.APIErrorOf(err); apiErr != nil {
		response.WriteError(ctx, c, apiErr)
	} else {
		response.WriteError(ctx, c, errs.ErrInternal)
	}
	c.Abort()
}

func denyBetaAccess(ctx context.Context, c *app.RequestContext, normalizedEmail, reason string) {
	route := string(c.Method()) + " " + string(c.Path())
	emailHash := ""
	if normalizedEmail != "" {
		emailHash = HashBetaEmail(normalizedEmail)
	}
	logger.CtxWarn(ctx, "beta.denied",
		zap.String("type", "beta.denied"),
		zap.String("request_id", meta.GetRequestID(ctx)),
		zap.String("route", route),
		zap.String("reason", reason),
		zap.String("email_hash", emailHash),
	)

	ExpireSessionCookies(c)
	response.WriteError(ctx, c, errs.New(errs.CodeBetaNotAllowed, ""))
	c.Abort()
}

// HashBetaEmail returns the stable, non-reversible 16-hex-char SHA-256 audit digest
// of a normalized email address (matching web/lib/beta/access.ts).
func HashBetaEmail(email string) string {
	sum := sha256.Sum256([]byte(serviceauth.NormalizeBetaEmail(email)))
	return hex.EncodeToString(sum[:])[:16]
}

// ExpireSessionCookies clears every CoffeeMode session cookie presented on the request
// (cm_auth.session_token, __Secure-cm_auth.session_token, cm_viewer) on the response.
// Matches web/lib/beta/session-cookies.ts: __Secure- cookies always keep the Secure
// attribute on deletion so browsers honor the expiry.
func ExpireSessionCookies(c *app.RequestContext) {
	if c == nil {
		return
	}
	cookieHeader := string(c.GetHeader("Cookie"))
	if cookieHeader == "" {
		return
	}
	https := isRequestHTTPS(c)
	for _, pair := range strings.Split(cookieHeader, ";") {
		eq := strings.IndexByte(pair, '=')
		if eq <= 0 {
			continue
		}
		name := strings.TrimSpace(pair[:eq])
		if !isSessionCookieName(name) {
			continue
		}
		cookie := &http.Cookie{
			Name:     name,
			Value:    "",
			Path:     "/",
			MaxAge:   -1, // net/http renders MaxAge < 0 as "Max-Age=0"
			HttpOnly: name != ViewerCookieName,
			SameSite: http.SameSiteLaxMode,
			Secure:   strings.HasPrefix(name, "__Secure-") || https,
		}
		c.Response.Header.Add("Set-Cookie", cookie.String())
	}
}

// RefreshSessionCookie emits a refreshed Set-Cookie header for the presented session
// cookie after a sliding 24h expiry extension, keeping HttpOnly/SameSite/Secure intact.
func RefreshSessionCookie(c *app.RequestContext, cookieName, cookieValue string) {
	if c == nil || cookieName == "" || cookieValue == "" {
		return
	}
	cookie := &http.Cookie{
		Name:     cookieName,
		Value:    cookieValue,
		Path:     "/",
		MaxAge:   int(serviceauth.SessionExpiresIn.Seconds()),
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   strings.HasPrefix(cookieName, "__Secure-") || isRequestHTTPS(c),
	}
	c.Response.Header.Add("Set-Cookie", cookie.String())
}

func isSessionCookieName(name string) bool {
	return name == SessionCookieName || name == SecureSessionCookieName || name == ViewerCookieName
}

func isRequestHTTPS(c *app.RequestContext) bool {
	if proto := strings.TrimSpace(string(c.GetHeader("X-Forwarded-Proto"))); proto != "" {
		return strings.EqualFold(proto, "https")
	}
	return strings.EqualFold(string(c.Request.URI().Scheme()), "https")
}

package middleware_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/meta"
	"coffeemode-api/middleware"
	"coffeemode-api/util"
)

func TestBetaGateMiddleware(t *testing.T) {
	t.Parallel()

	t.Run("passes through when beta is disabled", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		var nextCalled bool
		c.SetHandlers(app.HandlersChain{
			middleware.BetaGateMiddleware(
				middleware.WithBetaEnabledFunc(func() bool { return false }),
			),
			func(_ context.Context, c *app.RequestContext) {
				nextCalled = true
				c.Status(http.StatusOK)
			},
		})
		c.Next(context.Background())
		assert.True(t, nextCalled)
	})

	t.Run("passes through when betaExempt is set", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		var nextCalled bool
		c.SetHandlers(app.HandlersChain{
			middleware.BetaGateMiddleware(
				middleware.WithBetaEnabledFunc(func() bool { return true }),
				middleware.WithBetaExempt(),
			),
			func(_ context.Context, c *app.RequestContext) {
				nextCalled = true
				c.Status(http.StatusOK)
			},
		})
		c.Next(context.Background())
		assert.True(t, nextCalled)
	})

	t.Run("anonymous caller returns 401 unauthorized when beta enabled", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		var nextCalled bool
		c.SetHandlers(app.HandlersChain{
			middleware.BetaGateMiddleware(
				middleware.WithBetaEnabledFunc(func() bool { return true }),
				middleware.WithBetaChecker(&fakeAuthService{allowed: true}),
			),
			func(_ context.Context, _ *app.RequestContext) {
				nextCalled = true
			},
		})
		ctx := meta.WithRequestID(context.Background(), "req-beta-401")
		c.Next(ctx)

		assert.False(t, nextCalled)
		assert.Equal(t, http.StatusUnauthorized, c.Response.StatusCode())
		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, "unauthorized", body["error"])
		assert.Equal(t, "req-beta-401", body["request_id"])
	})

	t.Run("allowlisted user passes through", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		util.CtxSetAuthContext(c, &util.AuthContext{UserID: "u-1", Email: "Invited@Example.com"})
		checker := &fakeAuthService{allowed: true}
		var nextCalled bool
		c.SetHandlers(app.HandlersChain{
			middleware.BetaGateMiddleware(
				middleware.WithBetaEnabledFunc(func() bool { return true }),
				middleware.WithBetaChecker(checker),
			),
			func(_ context.Context, c *app.RequestContext) {
				nextCalled = true
				c.Status(http.StatusOK)
			},
		})
		c.Next(context.Background())
		assert.True(t, nextCalled)
		assert.Equal(t, "invited@example.com", checker.lastEmail)
	})

	t.Run("unlisted user returns 403 beta_not_allowed and expires session cookies", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		c.Request.Header.SetMethod(http.MethodGet)
		c.Request.SetRequestURI("/api/cafes")
		c.Request.Header.Set("X-Forwarded-Proto", "https")
		c.Request.Header.Set(
			"Cookie",
			"__Secure-cm_auth.session_token=s1.sig; cm_auth.session_token=s2.sig; cm_viewer=v1; other=keep",
		)
		util.CtxSetAuthContext(c, &util.AuthContext{UserID: "u-2", Email: "nope@example.com"})

		var nextCalled bool
		c.SetHandlers(app.HandlersChain{
			middleware.BetaGateMiddleware(
				middleware.WithBetaEnabledFunc(func() bool { return true }),
				middleware.WithBetaChecker(&fakeAuthService{allowed: false}),
			),
			func(_ context.Context, _ *app.RequestContext) {
				nextCalled = true
			},
		})
		ctx := meta.WithRequestID(context.Background(), "req-beta-403")
		c.Next(ctx)

		assert.False(t, nextCalled)
		assert.Equal(t, http.StatusForbidden, c.Response.StatusCode())

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, "beta_not_allowed", body["error"])
		assert.Equal(t, "req-beta-403", body["request_id"])

		var setCookies []string
		c.Response.Header.VisitAll(func(key, value []byte) {
			if strings.EqualFold(string(key), "Set-Cookie") {
				setCookies = append(setCookies, string(value))
			}
		})
		require.Len(t, setCookies, 3)

		joined := strings.Join(setCookies, "\n")
		assert.Contains(t, joined, "__Secure-cm_auth.session_token=; Path=/; Max-Age=0; HttpOnly; Secure; SameSite=Lax")
		assert.Contains(t, joined, "cm_auth.session_token=; Path=/; Max-Age=0; HttpOnly; Secure; SameSite=Lax")
		assert.Contains(t, joined, "cm_viewer=; Path=/; Max-Age=0; Secure; SameSite=Lax")
		assert.NotContains(t, joined, "other=")
	})

	t.Run("HashBetaEmail produces stable 16-char lowercase hex digest", func(t *testing.T) {
		t.Parallel()
		h1 := middleware.HashBetaEmail("  Alice@Example.com ")
		h2 := middleware.HashBetaEmail("alice@example.com")
		assert.Len(t, h1, 16)
		assert.Equal(t, h1, h2)
	})
}

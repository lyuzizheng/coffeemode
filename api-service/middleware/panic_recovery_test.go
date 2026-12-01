package middleware_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/middleware"
	"coffeemode-api/util"
)

func TestPanicRecoveryPreservesRequestID(t *testing.T) {
	t.Parallel()

	t.Run("preserves X-Request-ID set by LoggerMetadataMiddleware on downstream panic", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		c.Request.Header.SetMethod(http.MethodGet)
		c.Request.SetRequestURI("/api/boom")
		c.Request.Header.Set("X-Request-ID", "req-panic-fixed-123")

		c.SetHandlers(app.HandlersChain{
			middleware.PanicRecovery(),
			middleware.LoggerMetadataMiddleware(),
			func(_ context.Context, _ *app.RequestContext) {
				panic("unexpected nil dereference")
			},
		})
		c.Next(context.Background())

		assert.Equal(t, http.StatusInternalServerError, c.Response.StatusCode())
		headerReqID := string(c.Response.Header.Peek("X-Request-ID"))
		assert.Equal(t, "req-panic-fixed-123", headerReqID)

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, "internal_error", body["error"])
		assert.Equal(t, headerReqID, body["request_id"])
	})

	t.Run("generates a single shared request_id when header is absent", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		c.Request.Header.SetMethod(http.MethodGet)
		c.Request.SetRequestURI("/api/boom")

		c.SetHandlers(app.HandlersChain{
			middleware.PanicRecovery(),
			middleware.LoggerMetadataMiddleware(),
			func(_ context.Context, _ *app.RequestContext) {
				panic("boom")
			},
		})
		c.Next(context.Background())

		assert.Equal(t, http.StatusInternalServerError, c.Response.StatusCode())
		headerReqID := string(c.Response.Header.Peek("X-Request-ID"))
		require.NotEmpty(t, headerReqID)

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, headerReqID, body["request_id"])
	})
}

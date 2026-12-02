package response_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/meta"
	"coffeemode-api/common/response"
	"coffeemode-api/util"
)

func TestBuildErrorEnvelope(t *testing.T) {
	t.Parallel()

	t.Run("4xx with request id and details", func(t *testing.T) {
		t.Parallel()
		ctx := meta.WithRequestID(context.Background(), "req-123")
		apiErr := errs.New(errs.CodeCafeExists, "already exists").WithDetails(map[string]any{"cafe_id": "c-1"})
		env := response.BuildErrorEnvelope(ctx, apiErr)

		assert.Equal(t, "cafe_exists", env.Error)
		assert.Equal(t, "already exists", env.Message)
		assert.Equal(t, "req-123", env.RequestID)
		assert.Equal(t, "c-1", env.Details["cafe_id"])
	})

	t.Run("5xx generates request_id when absent", func(t *testing.T) {
		t.Parallel()
		env := response.BuildErrorEnvelope(context.Background(), errs.ErrInternal)
		assert.Equal(t, "internal_error", env.Error)
		assert.NotEmpty(t, env.RequestID)
	})

	t.Run("4xx without request_id omits request_id", func(t *testing.T) {
		t.Parallel()
		env := response.BuildErrorEnvelope(context.Background(), errs.ErrNotFound)
		assert.Equal(t, "not_found", env.Error)
		assert.Empty(t, env.RequestID)
	})
}

func TestWriteErrorAndOK(t *testing.T) {
	t.Parallel()

	t.Run("WriteError sets status, flat JSON, and metadata error code", func(t *testing.T) {
		t.Parallel()
		md := &meta.LogMetadata{}
		ctx := meta.WithMetadata(meta.WithRequestID(context.Background(), "req-xyz"), md)
		c := app.NewContext(0)

		response.WriteError(ctx, c, errs.ErrDBUnavailable)

		assert.Equal(t, http.StatusServiceUnavailable, c.Response.StatusCode())
		assert.Equal(t, string(errs.CodeDBUnavailable), md.ErrorCode)

		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, "db_unavailable", body["error"])
		assert.Equal(t, "database unavailable", body["message"])
		assert.Equal(t, "req-xyz", body["request_id"])
	})

	t.Run("OK writes 200 JSON", func(t *testing.T) {
		t.Parallel()
		c := app.NewContext(0)
		response.OK(c, map[string]any{"ok": true})

		assert.Equal(t, http.StatusOK, c.Response.StatusCode())
		body, err := util.UnmarshalToMap(c.Response.Body())
		require.NoError(t, err)
		assert.Equal(t, true, body["ok"])
	})
}

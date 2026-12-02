// Package middleware implements global and route-level Hertz HTTP middlewares.
package middleware

import (
	"context"
	"runtime/debug"
	"strings"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/google/uuid"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/meta"
	"coffeemode-api/common/response"
)

// PanicRecovery recovers from panics in downstream handlers, preserves or assigns
// a single X-Request-ID across header and JSON body, logs the stack trace with
// request_id enrichment, and writes a Spec 0011 500 internal_error envelope.
func PanicRecovery() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		defer func() {
			if r := recover(); r != nil {
				reqID := meta.GetRequestID(ctx)
				if reqID == "" {
					reqID = strings.TrimSpace(string(c.Response.Header.Peek("X-Request-ID")))
				}
				if reqID == "" {
					reqID = strings.TrimSpace(string(c.GetHeader("X-Request-ID")))
				}
				if reqID == "" {
					reqID = uuid.NewString()
				}
				c.Header("X-Request-ID", reqID)
				ctx = meta.WithRequestID(ctx, reqID)

				logger.CtxErrorf(ctx, "panic recovered: %v\n%s", r, debug.Stack())
				response.WriteError(ctx, c, errs.ErrInternal)
				c.Abort()
			}
		}()
		c.Next(ctx)
	}
}

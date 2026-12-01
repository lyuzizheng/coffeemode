// Package middleware implements global and route-level Hertz HTTP middlewares.
package middleware

import (
	"context"
	"runtime/debug"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/response"
)

// PanicRecovery recovers from panics in downstream handlers, logs the stack trace
// with request_id enrichment, and writes a Spec 0011 500 internal_error envelope.
func PanicRecovery() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		defer func() {
			if r := recover(); r != nil {
				logger.CtxErrorf(ctx, "panic recovered: %v\n%s", r, debug.Stack())
				response.WriteError(ctx, c, errs.ErrInternal)
				c.Abort()
			}
		}()
		c.Next(ctx)
	}
}

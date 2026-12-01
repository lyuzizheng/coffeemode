package middleware

import (
	"context"
	"time"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/meta"
	"coffeemode-api/common/metrics"
)

// MetricsMiddleware records Prometheus HTTP request count, latency, and in-flight gauge.
func MetricsMiddleware() app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if string(c.Path()) == "/metrics" {
			c.Next(ctx)
			return
		}

		metrics.HTTPRequestInFlight.Inc()
		defer metrics.HTTPRequestInFlight.Dec()

		start := time.Now()
		c.Next(ctx)

		handlerPath := c.FullPath()
		if handlerPath == "" {
			handlerPath = string(c.Path())
		}
		method := string(c.Method())
		errorCode := ""
		if md := meta.GetMetadataFromContext(ctx); md != nil {
			if md.StartTime != nil && !md.StartTime.IsZero() {
				start = *md.StartTime
			}
			errorCode = md.ErrorCode
		}

		durationMs := time.Since(start).Milliseconds()
		metrics.RecordHTTPRequest(handlerPath, method, c.Response.StatusCode(), errorCode, durationMs)
	}
}

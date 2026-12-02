// Package metrics registers and records Prometheus HTTP collectors.
package metrics

import (
	"context"
	"errors"
	"strconv"

	"github.com/prometheus/client_golang/prometheus"

	"coffeemode-api/common/logger"
)

const (
	metricsNamespace = "coffeemode"
	metricsSubsystem = "http"
)

var (
	// HTTPRequestDuration tracks HTTP request latency distributions in milliseconds.
	HTTPRequestDuration = prometheus.NewHistogramVec(
		prometheus.HistogramOpts{
			Namespace: metricsNamespace,
			Subsystem: metricsSubsystem,
			Name:      "request_duration_milliseconds",
			Help:      "HTTP request latency distributions in milliseconds",
			Buckets:   []float64{5, 10, 25, 50, 100, 250, 500, 1000, 2500, 5000},
		},
		[]string{"handler", "method", "status_code", "error_code"},
	)

	// HTTPRequestTotal counts HTTP requests by route, method, status, and error code.
	HTTPRequestTotal = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: metricsNamespace,
			Subsystem: metricsSubsystem,
			Name:      "requests_total",
			Help:      "Total number of HTTP requests",
		},
		[]string{"handler", "method", "status_code", "error_code"},
	)

	// HTTPRequestInFlight tracks the number of HTTP requests currently being served.
	HTTPRequestInFlight = prometheus.NewGauge(
		prometheus.GaugeOpts{
			Namespace: metricsNamespace,
			Subsystem: metricsSubsystem,
			Name:      "requests_in_flight",
			Help:      "Current number of HTTP requests being served",
		},
	)

	// CafesCreated counts successfully committed cafe creations by source (google | apple | manual).
	CafesCreated = prometheus.NewCounterVec(
		prometheus.CounterOpts{
			Namespace: metricsNamespace,
			Name:      "cafes_created_total",
			Help:      "Total number of cafes created (successful POST /api/cafes)",
		},
		[]string{"source"},
	)
)

// Initialize registers all Prometheus collectors. It is idempotent and safe to call repeatedly.
func Initialize(ctx context.Context) {
	for _, collector := range []prometheus.Collector{
		HTTPRequestDuration,
		HTTPRequestTotal,
		HTTPRequestInFlight,
		CafesCreated,
	} {
		if err := prometheus.Register(collector); err != nil {
			var alreadyRegistered prometheus.AlreadyRegisteredError
			if !errors.As(err, &alreadyRegistered) {
				logger.CtxErrorf(ctx, "[metrics] failed to register collector: %v", err)
			}
		}
	}
	logger.CtxInfof(ctx, "[metrics] Prometheus metrics initialized")
}

// RecordHTTPRequest observes latency and increments the total counter for a completed request.
func RecordHTTPRequest(handler, method string, status int, errorCode string, durationMs int64) {
	labels := prometheus.Labels{
		"handler":     handler,
		"method":      method,
		"status_code": strconv.Itoa(status),
		"error_code":  errorCode,
	}
	HTTPRequestDuration.With(labels).Observe(float64(durationMs))
	HTTPRequestTotal.With(labels).Inc()
}

// RecordCafeCreated increments the cafes_created counter for the given source ("google", "apple", or "manual").
func RecordCafeCreated(source string) {
	if source == "" {
		source = "manual"
	}
	CafesCreated.With(prometheus.Labels{"source": source}).Inc()
}

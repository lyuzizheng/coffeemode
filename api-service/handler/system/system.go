// Package system implements HTTP handlers for /ping, /api/health, /api/heartbeat, and /api/config.
package system

import (
	"context"
	"net/http"

	"github.com/cloudwego/hertz/pkg/app"

	"coffeemode-api/common/errs"
	"coffeemode-api/dto"
	servicesystem "coffeemode-api/service/system"
)

// EmptyRequest is a placeholder request struct for parameterless endpoints.
type EmptyRequest struct{}

var systemSvc servicesystem.Service

// SetService injects a system Service (used in composition root and unit tests).
func SetService(svc servicesystem.Service) {
	systemSvc = svc
}

func resolveService() servicesystem.Service {
	if systemSvc != nil {
		return systemSvc
	}
	return servicesystem.GetService()
}

// Ping handles GET /ping.
func Ping(_ context.Context, _ *app.RequestContext, _ *EmptyRequest) (*dto.PingResponse, error) {
	return &dto.PingResponse{Message: "pong"}, nil
}

// Health handles GET /api/health, matching web/app/api/health/route.ts.
func Health(ctx context.Context, _ *app.RequestContext, _ *EmptyRequest) (*dto.HealthResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrInternal
	}
	return svc.Health(ctx), nil
}

// HealthHead handles HEAD /api/health with 200 and an empty body.
func HealthHead(_ context.Context, c *app.RequestContext) {
	c.Status(http.StatusOK)
}

// Heartbeat handles GET /api/heartbeat, matching web/app/api/heartbeat/route.ts.
func Heartbeat(ctx context.Context, _ *app.RequestContext, _ *EmptyRequest) (*dto.HeartbeatResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrDBUnavailable
	}
	return svc.Heartbeat(ctx)
}

// Config handles GET /api/config, matching web/app/api/config/route.ts including Cache-Control.
func Config(ctx context.Context, c *app.RequestContext, _ *EmptyRequest) (*dto.RuntimeConfigResponse, error) {
	svc := resolveService()
	if svc == nil {
		return nil, errs.ErrDBUnavailable
	}
	resp, err := svc.GetRuntimeConfig(ctx)
	if err != nil {
		return nil, err
	}
	c.Header("Cache-Control", svc.ConfigCacheControl())
	return resp, nil
}

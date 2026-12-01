package main

import (
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	handlercore "coffeemode-api/handler"
	handlersystem "coffeemode-api/handler/system"
	"coffeemode-api/middleware"
)

func registerRoutes(r *server.Hertz) {
	r.GET("/ping", handlercore.WrapCustomHandler(handlersystem.Ping))
	r.GET("/metrics", adaptor.HertzHandler(promhttp.Handler()))

	api := r.Group("/api")
	api.GET(
		"/health",
		middleware.RateLimitMiddleware("health", middleware.WithBypassUnknownClients()),
		handlercore.WrapCustomHandler(handlersystem.Health),
	)
	api.HEAD(
		"/health",
		middleware.RateLimitMiddleware("health", middleware.WithBypassUnknownClients()),
		handlersystem.HealthHead,
	)
	api.GET(
		"/heartbeat",
		middleware.RateLimitMiddleware("heartbeat", middleware.WithIPOnly()),
		handlercore.WrapCustomHandler(handlersystem.Heartbeat),
	)
	api.GET(
		"/config",
		middleware.RateLimitMiddleware("runtime-config", middleware.WithIPOnly()),
		handlercore.WrapCustomHandler(handlersystem.Config),
	)
}

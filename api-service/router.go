package main

import (
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	handlercore "coffeemode-api/handler"
	handlersystem "coffeemode-api/handler/system"
)

func registerRoutes(r *server.Hertz) {
	r.GET("/ping", handlercore.WrapCustomHandler(handlersystem.Ping))
	r.GET("/metrics", adaptor.HertzHandler(promhttp.Handler()))

	api := r.Group("/api")
	api.GET("/health", handlercore.WrapCustomHandler(handlersystem.Health))
	api.HEAD("/health", handlersystem.HealthHead)
	api.GET("/heartbeat", handlercore.WrapCustomHandler(handlersystem.Heartbeat))
	api.GET("/config", handlercore.WrapCustomHandler(handlersystem.Config))
}

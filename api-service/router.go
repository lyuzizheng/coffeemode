package main

import (
	"github.com/cloudwego/hertz/pkg/app/server"
	"github.com/cloudwego/hertz/pkg/common/adaptor"
	"github.com/cloudwego/hertz/pkg/route"
	"github.com/prometheus/client_golang/prometheus/promhttp"

	handlercore "coffeemode-api/handler"
	handlercafes "coffeemode-api/handler/cafes"
	handlercheckins "coffeemode-api/handler/checkins"
	handlerimages "coffeemode-api/handler/images"
	handlerplaces "coffeemode-api/handler/places"
	handlersystem "coffeemode-api/handler/system"
	"coffeemode-api/middleware"
)

func registerRoutes(r *server.Hertz) {
	r.GET("/ping", handlercore.WrapCustomHandler(handlersystem.Ping))
	r.GET("/metrics", adaptor.HertzHandler(promhttp.Handler()))

	api := r.Group("/api")
	registerSystemRoutes(api)
	registerPlacesRoutes(api)
	registerImagesRoutes(api)
	registerCafesRoutes(api)
	registerCheckInsRoutes(api)
}

func registerSystemRoutes(api *route.RouterGroup) {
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

func registerPlacesRoutes(api *route.RouterGroup) {
	places := api.Group("/places")
	places.GET(
		"/search",
		middleware.OptionalAuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("places"),
		handlercore.WrapCustomHandler(handlerplaces.Search),
	)
	places.GET(
		"/autocomplete",
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("places-autocomplete"),
		handlercore.WrapCustomHandler(handlerplaces.Autocomplete),
	)
	places.GET(
		"/details",
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("places"),
		handlercore.WrapCustomHandler(handlerplaces.Details),
	)
	places.POST(
		"/external",
		middleware.OriginMiddleware(),
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("places"),
		handlercore.WrapCustomHandler(handlerplaces.StoreExternal),
	)
	places.POST(
		"/resolve",
		middleware.OriginMiddleware(),
		middleware.OptionalAuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("places"),
		handlercore.WrapCustomHandler(handlerplaces.Resolve),
	)

	api.GET(
		"/mapkit-token",
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("places"),
		handlercore.WrapCustomHandler(handlerplaces.MapKitToken),
	)
}

func registerImagesRoutes(api *route.RouterGroup) {
	images := api.Group("/images")
	images.POST(
		"/upload",
		middleware.OriginMiddleware(),
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("images"),
		handlercore.WrapCustomHandler(handlerimages.Upload),
	)
}

func registerCafesRoutes(api *route.RouterGroup) {
	cafes := api.Group("/cafes")
	cafes.GET(
		"",
		middleware.OptionalAuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-read"),
		handlercore.WrapCustomHandler(handlercafes.ListNearby),
	)
	cafes.POST(
		"",
		middleware.OriginMiddleware(),
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-write"),
		handlercore.WrapCreatedHandler(handlercafes.Create),
	)
	// Static /sitemap must be registered before /:id so Hertz does not match "sitemap" as :id.
	cafes.GET(
		"/sitemap",
		middleware.RateLimitMiddleware("cafes-read", middleware.WithIPOnly()),
		handlercore.WrapCustomHandler(handlercafes.Sitemap),
	)
	cafes.GET(
		"/:id",
		middleware.OptionalAuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-read"),
		handlercore.WrapCustomHandler(handlercafes.GetDetail),
	)
	cafes.DELETE(
		"/:id",
		middleware.OriginMiddleware(),
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-write"),
		handlercore.WrapCustomHandler(handlercafes.Delete),
	)
	cafes.GET(
		"/:id/recovery",
		middleware.OptionalAuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-read"),
		handlercore.WrapCustomHandler(handlercafes.Recovery),
	)
	cafes.PATCH(
		"/:id/visibility",
		middleware.OriginMiddleware(),
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-write"),
		handlercore.WrapCustomHandler(handlercafes.SetVisibility),
	)
	cafes.GET(
		"/:id/checkins",
		middleware.OptionalAuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-read"),
		handlercore.WrapCustomHandler(handlercheckins.ListForCafe),
	)
}

func registerCheckInsRoutes(api *route.RouterGroup) {
	checkins := api.Group("/checkins")
	checkins.POST(
		"",
		middleware.OriginMiddleware(),
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-write"),
		handlercheckins.Create,
	)
	// Static /last must be registered before /:id so Hertz does not match "last" as :id.
	checkins.GET(
		"/last",
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-read"),
		handlercore.WrapCustomHandler(handlercheckins.GetLast),
	)
	checkins.PATCH(
		"/:id",
		middleware.OriginMiddleware(),
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-write"),
		handlercore.WrapCustomHandler(handlercheckins.Update),
	)
	checkins.DELETE(
		"/:id",
		middleware.OriginMiddleware(),
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-write"),
		handlercore.WrapCustomHandler(handlercheckins.Delete),
	)
	checkins.POST(
		"/:id/like",
		middleware.OriginMiddleware(),
		middleware.AuthMiddleware(),
		middleware.BetaGateMiddleware(),
		middleware.RateLimitMiddleware("cafes-write"),
		handlercore.WrapCustomHandler(handlercheckins.ToggleLike),
	)
}

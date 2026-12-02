package main

import (
	"context"
	"time"

	"github.com/cloudwego/hertz/pkg/app/server"
	hertzconfig "github.com/cloudwego/hertz/pkg/common/config"
	"github.com/cloudwego/hertz/pkg/common/hlog"

	"coffeemode-api/common/cache"
	"coffeemode-api/common/logger"
	"coffeemode-api/common/metrics"
	"coffeemode-api/config"
	"coffeemode-api/dal"
	"coffeemode-api/dal/postgres"
	"coffeemode-api/integration"
	"coffeemode-api/middleware"
	"coffeemode-api/service"
)

func main() {
	// 1. Load & validate configuration
	config.Init()

	// 2. Initialize structured Zap logger and bridge into Hertz
	isDebug := !config.AppConfig.IsProduction()
	zapLogger := logger.NewLogger(isDebug, logger.WithEnvironment(config.AppConfig.Environment))
	defer zapLogger.Stop()
	hlog.SetLogger(zapLogger)
	if isDebug {
		hlog.SetLevel(hlog.LevelDebug)
	} else {
		hlog.SetLevel(hlog.LevelInfo)
	}
	logger.CtxInfof(context.Background(), "logger initialized: env=%s version=%s",
		config.AppConfig.Environment, config.AppConfig.AppVersion)

	// 3. Initialize Prometheus HTTP collectors
	metrics.Initialize(context.Background())

	// 4. Initialize Postgres pool (and optionally run embedded migrations)
	dal.Init(config.AppConfig)
	defer postgres.Close()
	if config.AppConfig.RunMigrationsOnBoot {
		dal.RunMigrations(config.AppConfig.MigrationsDatabaseURL)
	}

	// 5. Initialize cache
	cache.Init(cache.Config{
		Enabled:    config.AppConfig.CacheEnabled,
		Backend:    config.AppConfig.CacheBackend,
		DefaultTTL: time.Duration(config.AppConfig.CacheDefaultTTL) * time.Second,
	})

	// 6. Initialize outbound integration clients & domain services
	integration.Init(config.AppConfig)
	service.Init()

	// 7. Create Hertz server with global middleware chain
	srvOpts := []hertzconfig.Option{server.WithHostPorts(config.AppConfig.ServerPort)}
	if config.AppConfig.Environment == "testing" {
		srvOpts = append(srvOpts, server.WithExitWaitTime(200*time.Millisecond))
	}
	h := server.Default(srvOpts...)
	h.Use(middleware.PanicRecovery())
	h.Use(middleware.CORSConfig())
	h.Use(middleware.LoggerMetadataMiddleware())
	h.Use(middleware.MetricsMiddleware())

	registerRoutes(h)
	h.Spin()
}

// Package dal initializes database connections and runs schema migrations.
package dal

import (
	"context"

	"coffeemode-api/common/logger"
	"coffeemode-api/config"
	"coffeemode-api/dal/postgres"
)

// Init initializes the Postgres connection pool from cfg.
func Init(cfg *config.Config) {
	ctx := context.Background()
	pgCfg := &postgres.Config{
		DatabaseURL: cfg.DatabaseURL,
	}
	if err := postgres.InitPgx(ctx, pgCfg); err != nil {
		logger.CtxFatalf(ctx, "[dal.Init] pgx initialization failed: %v", err)
	}
}

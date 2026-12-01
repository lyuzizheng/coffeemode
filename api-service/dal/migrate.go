package dal

import (
	"context"
	"errors"

	"github.com/golang-migrate/migrate/v4"
	_ "github.com/golang-migrate/migrate/v4/database/postgres" // register postgres migrate driver
	"github.com/golang-migrate/migrate/v4/source/iofs"

	"coffeemode-api/common/logger"
	"coffeemode-api/db"
)

// RunMigrations applies all embedded SQL migrations against databaseURL.
func RunMigrations(databaseURL string) {
	ctx := context.Background()
	if databaseURL == "" {
		logger.CtxFatalf(ctx, "[dal.RunMigrations] database URL is empty")
	}

	logger.CtxInfof(ctx, "[dal.RunMigrations] running embedded migrations...")

	sourceDriver, err := iofs.New(db.MigrationsFS, "migrations")
	if err != nil {
		logger.CtxFatalf(ctx, "[dal.RunMigrations] iofs source init failed: %v", err)
	}

	m, err := migrate.NewWithSourceInstance("iofs", sourceDriver, databaseURL)
	if err != nil {
		logger.CtxFatalf(ctx, "[dal.RunMigrations] migrate init failed: %v", err)
	}
	defer func() {
		srcErr, dbErr := m.Close()
		if srcErr != nil || dbErr != nil {
			logger.CtxWarnf(ctx, "[dal.RunMigrations] migrate close error: src=%v db=%v", srcErr, dbErr)
		}
	}()

	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		logger.CtxFatalf(ctx, "[dal.RunMigrations] migrate up failed: %v", err)
	}

	version, dirty, verr := m.Version()
	if verr != nil {
		logger.CtxWarnf(ctx, "[dal.RunMigrations] migration version unavailable: %v", verr)
		return
	}
	logger.CtxInfof(ctx, "[dal.RunMigrations] migrations up to date: version=%d dirty=%v", version, dirty)
}

// Package postgres manages the pgxpool.Pool connection pool.
package postgres

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"coffeemode-api/common/logger"
)

const (
	defaultMaxConns        = 10
	defaultMinConns        = 2
	defaultMaxConnLifetime = time.Hour
)

var (
	pool *pgxpool.Pool
	once sync.Once
)

// Config configures the Postgres connection pool.
type Config struct {
	DatabaseURL string
	MaxConns    int32
	MinConns    int32
}

// InitPgx initializes the singleton pgxpool.Pool and verifies connectivity with Ping.
func InitPgx(ctx context.Context, cfg *Config) error {
	var initErr error
	once.Do(func() {
		poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
		if err != nil {
			initErr = fmt.Errorf("parse database url: %w", err)
			return
		}
		logger.CtxInfof(ctx, "[postgres] connecting: host=%s port=%d dbname=%s user=%s",
			poolCfg.ConnConfig.Host, poolCfg.ConnConfig.Port, poolCfg.ConnConfig.Database, poolCfg.ConnConfig.User)

		if cfg.MaxConns > 0 {
			poolCfg.MaxConns = cfg.MaxConns
		} else {
			poolCfg.MaxConns = defaultMaxConns
		}
		if cfg.MinConns > 0 {
			poolCfg.MinConns = cfg.MinConns
		} else {
			poolCfg.MinConns = defaultMinConns
		}
		poolCfg.MaxConnLifetime = defaultMaxConnLifetime

		p, err := pgxpool.NewWithConfig(ctx, poolCfg)
		if err != nil {
			initErr = fmt.Errorf("create pgx pool: %w", err)
			return
		}
		if err := p.Ping(ctx); err != nil {
			p.Close()
			initErr = fmt.Errorf("ping database: %w", err)
			return
		}
		pool = p
	})
	return initErr
}

// GetPool returns the initialized pgxpool.Pool (or nil before InitPgx).
func GetPool() *pgxpool.Pool {
	return pool
}

// Close closes the connection pool if initialized.
func Close() {
	if pool != nil {
		pool.Close()
	}
}

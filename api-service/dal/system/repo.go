// Package system provides database access for system health, heartbeat, and runtime_config reads.
package system

import (
	"context"

	"coffeemode-api/dal/model"
)

// Repository defines the data-access contract for the system domain.
type Repository interface {
	Ping(ctx context.Context) error
	ListActiveRuntimeConfig(ctx context.Context, keys []string) ([]model.RuntimeConfig, error)
}

type repo struct {
	q model.Querier
}

// NewRepository constructs a system Repository backed by a sqlc model.Querier.
func NewRepository(q model.Querier) Repository {
	return &repo{q: q}
}

func (r *repo) Ping(ctx context.Context) error {
	_, err := r.q.Ping(ctx)
	return err
}

func (r *repo) ListActiveRuntimeConfig(ctx context.Context, keys []string) ([]model.RuntimeConfig, error) {
	return r.q.ListActiveRuntimeConfig(ctx, keys)
}

// Package auth provides Postgres data access for Better Auth session
// verification, sliding refresh, session deletion, and closed-beta allowlist checks.
package auth

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/dal/model"
	"coffeemode-api/util/dbutil"
)

// SessionRecord is the hydrated auth_session + auth_user join row.
type SessionRecord struct {
	ID        string
	UserID    string
	Email     string
	Name      string
	Image     string
	ExpiresAt time.Time
	UpdatedAt time.Time
}

// Repository defines the data-access contract for auth sessions and beta allowlist.
type Repository interface {
	FindSessionByToken(ctx context.Context, token string) (SessionRecord, bool, error)
	DeleteSessionByID(ctx context.Context, sessionID string) error
	DeleteSessionByToken(ctx context.Context, token string) error
	RefreshSessionExpiry(ctx context.Context, sessionID string, expiresAt time.Time) (bool, error)
	IsBetaEmailAllowed(ctx context.Context, email string) (bool, error)
}

type repo struct {
	q model.Querier
}

// NewRepository constructs an auth Repository backed by a sqlc model.Querier.
func NewRepository(q model.Querier) Repository {
	return &repo{q: q}
}

func (r *repo) FindSessionByToken(ctx context.Context, token string) (SessionRecord, bool, error) {
	row, err := r.q.FindSessionByToken(ctx, token)
	row, found, err := dbutil.WrapNotFound(ctx, "auth.FindSessionByToken", row, err)
	if err != nil || !found {
		return SessionRecord{}, false, err
	}
	return SessionRecord{
		ID:        pgUUIDToString(row.ID),
		UserID:    pgUUIDToString(row.UserID),
		Email:     row.Email,
		Name:      row.Name,
		Image:     row.Image.String,
		ExpiresAt: row.ExpiresAt.Time,
		UpdatedAt: row.UpdatedAt.Time,
	}, true, nil
}

func (r *repo) DeleteSessionByID(ctx context.Context, sessionID string) error {
	id, err := parsePgUUID(sessionID)
	if err != nil {
		return dbutil.Wrap(ctx, "auth.DeleteSessionByID", err)
	}
	return dbutil.Wrap(ctx, "auth.DeleteSessionByID", r.q.DeleteSessionByID(ctx, id))
}

func (r *repo) DeleteSessionByToken(ctx context.Context, token string) error {
	return dbutil.Wrap(ctx, "auth.DeleteSessionByToken", r.q.DeleteSessionByToken(ctx, token))
}

func (r *repo) RefreshSessionExpiry(ctx context.Context, sessionID string, expiresAt time.Time) (bool, error) {
	id, err := parsePgUUID(sessionID)
	if err != nil {
		return false, dbutil.Wrap(ctx, "auth.RefreshSessionExpiry", err)
	}
	rowsAffected, err := r.q.RefreshSessionExpiry(ctx, model.RefreshSessionExpiryParams{
		ID:        id,
		ExpiresAt: pgtype.Timestamptz{Time: expiresAt.UTC(), Valid: true},
	})
	rowsAffected, err = dbutil.WrapWithResult(ctx, "auth.RefreshSessionExpiry", rowsAffected, err)
	if err != nil {
		return false, err
	}
	return rowsAffected > 0, nil
}

func (r *repo) IsBetaEmailAllowed(ctx context.Context, email string) (bool, error) {
	allowed, err := r.q.IsBetaEmailAllowed(ctx, email)
	return dbutil.WrapWithResult(ctx, "auth.IsBetaEmailAllowed", allowed, err)
}

func pgUUIDToString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

func parsePgUUID(raw string) (pgtype.UUID, error) {
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, nil
}

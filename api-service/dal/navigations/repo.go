// Package navigations provides Postgres persistence for navigation intents and the return-visit prompt queue.
package navigations

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/dal/model"
	"coffeemode-api/util/dbutil"
)

// PromptParams holds eligibility thresholds for the prompt queue (from app.yaml promptQueue).
type PromptParams struct {
	MinAgeHours     float64
	ExpiryDays      float64
	ReaskDelayHours float64
	MaxReasks       int
}

// RecordedRow is the row returned by RecordNavigation.
type RecordedRow struct {
	ID        string
	Resolved  bool
	CreatedAt time.Time
}

// PromptRow is the row returned by NextNavigationPrompt.
type PromptRow struct {
	ID        string
	CreatedAt time.Time
	CafeID    string
	CafeName  string
	CafeCover *string
}

// Repository defines Postgres operations for the navigations domain.
type Repository interface {
	RecordNavigation(ctx context.Context, userID, cafeID string) (*RecordedRow, bool, error)
	NextNavigationPrompt(ctx context.Context, userID string, params PromptParams) (*PromptRow, bool, error)
	ResolveNavigationStack(ctx context.Context, userID, navID, outcome string) (int64, error)
	DeferNavigationStack(ctx context.Context, userID, navID string, maxReasks int) (int64, error)
	GetNavigationOutcome(ctx context.Context, userID, navID string) (*string, bool, error)
}

type repo struct {
	q *model.Queries
}

// NewRepository constructs a navigations Repository backed by sqlc Queries.
func NewRepository(q *model.Queries) Repository {
	return &repo{q: q}
}

func (r *repo) RecordNavigation(ctx context.Context, userID, cafeID string) (*RecordedRow, bool, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil, false, nil
	}
	cID, ok := parsePgUUID(cafeID)
	if !ok {
		return nil, false, nil
	}
	row, err := r.q.RecordNavigation(ctx, model.RecordNavigationParams{
		CafeID: cID,
		UserID: uID,
	})
	wrapped, found, wrapErr := dbutil.WrapNotFound(ctx, "dal.navigations.RecordNavigation", row, err)
	if wrapErr != nil || !found {
		return nil, found, wrapErr
	}
	return &RecordedRow{
		ID:        uuidString(wrapped.ID),
		Resolved:  wrapped.Resolved.Bool,
		CreatedAt: wrapped.CreatedAt.Time.UTC(),
	}, true, nil
}

func (r *repo) NextNavigationPrompt(
	ctx context.Context,
	userID string,
	params PromptParams,
) (*PromptRow, bool, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil, false, nil
	}
	row, err := r.q.NextNavigationPrompt(ctx, model.NextNavigationPromptParams{
		UserID:          uID,
		MaxReasks:       clampInt32(params.MaxReasks),
		MinAgeHours:     params.MinAgeHours,
		ExpiryDays:      params.ExpiryDays,
		ReaskDelayHours: params.ReaskDelayHours,
	})
	wrapped, found, wrapErr := dbutil.WrapNotFound(ctx, "dal.navigations.NextNavigationPrompt", row, err)
	if wrapErr != nil || !found {
		return nil, found, wrapErr
	}
	var cover *string
	if wrapped.CafeCover != "" {
		c := wrapped.CafeCover
		cover = &c
	}
	return &PromptRow{
		ID:        uuidString(wrapped.ID),
		CreatedAt: wrapped.CreatedAt.Time.UTC(),
		CafeID:    uuidString(wrapped.CafeID),
		CafeName:  wrapped.CafeName,
		CafeCover: cover,
	}, true, nil
}

func (r *repo) ResolveNavigationStack(ctx context.Context, userID, navID, outcome string) (int64, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return 0, nil
	}
	nID, ok := parsePgUUID(navID)
	if !ok {
		return 0, nil
	}
	n, err := r.q.ResolveNavigationStack(ctx, model.ResolveNavigationStackParams{
		Outcome: outcome,
		UserID:  uID,
		ID:      nID,
	})
	return dbutil.WrapWithResult(ctx, "dal.navigations.ResolveNavigationStack", n, err)
}

func (r *repo) DeferNavigationStack(ctx context.Context, userID, navID string, maxReasks int) (int64, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return 0, nil
	}
	nID, ok := parsePgUUID(navID)
	if !ok {
		return 0, nil
	}
	n, err := r.q.DeferNavigationStack(ctx, model.DeferNavigationStackParams{
		MaxReasks: clampInt32(maxReasks),
		UserID:    uID,
		ID:        nID,
	})
	return dbutil.WrapWithResult(ctx, "dal.navigations.DeferNavigationStack", n, err)
}

func (r *repo) GetNavigationOutcome(ctx context.Context, userID, navID string) (*string, bool, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil, false, nil
	}
	nID, ok := parsePgUUID(navID)
	if !ok {
		return nil, false, nil
	}
	outcome, err := r.q.GetNavigationOutcome(ctx, model.GetNavigationOutcomeParams{
		ID:     nID,
		UserID: uID,
	})
	wrapped, found, wrapErr := dbutil.WrapNotFound(ctx, "dal.navigations.GetNavigationOutcome", outcome, err)
	if wrapErr != nil || !found {
		return nil, found, wrapErr
	}
	if !wrapped.Valid {
		return nil, true, nil
	}
	v := wrapped.String
	return &v, true, nil
}

func parsePgUUID(raw string) (pgtype.UUID, bool) {
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, false
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, true
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

func clampInt32(v int) int32 {
	if v < 0 {
		return 0
	}
	if v > 1<<30 {
		return 1 << 30
	}
	return int32(v)
}

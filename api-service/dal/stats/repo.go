// Package stats provides Postgres data access for work_stats aggregation.
package stats

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"coffeemode-api/dal/model"
	"coffeemode-api/dto"
	"coffeemode-api/util"
	"coffeemode-api/util/dbutil"
	"coffeemode-api/util/validation"
)

// ErrInvalidID indicates an invalid UUID was supplied for a required identifier.
var ErrInvalidID = errors.New("invalid cafe or user ID")

// ErrPoolNotConfigured indicates BeginTx was called without an underlying pgxpool.Pool.
var ErrPoolNotConfigured = errors.New("postgres pool not configured")

// CheckInRow is the narrow check-in projection needed by work_stats aggregation.
type CheckInRow struct {
	ID         string
	CafeID     string
	UserID     string
	Scores     dto.CheckInScores
	MaxStay    *string
	LikesCount int
	VisitedAt  time.Time
	CreatedAt  time.Time
}

// Repository defines the data-access contract for work_stats aggregation.
type Repository interface {
	BeginTx(ctx context.Context) (pgx.Tx, error)
	WithTx(tx pgx.Tx) Repository
	LockCafeForUpdate(ctx context.Context, cafeID string) error
	LockCafeWorkStatsForUpdate(ctx context.Context, cafeID string) ([]byte, error)
	ListLiveCheckInsByCafe(ctx context.Context, cafeID string) ([]CheckInRow, error)
	ListLiveCheckInsByCafeAndUser(ctx context.Context, cafeID, userID string) ([]CheckInRow, error)
	CountLiveCheckInsByCafe(ctx context.Context, cafeID string) (int, error)
	UpdateCafeWorkStats(ctx context.Context, cafeID string, statsJSON []byte) error
	ListLiveCafeIDs(ctx context.Context) ([]string, error)
}

type repo struct {
	pool   *pgxpool.Pool
	q      model.Querier
	withTx func(pgx.Tx) model.Querier
}

// NewRepository constructs a stats Repository backed by pgxpool.Pool and *model.Queries.
func NewRepository(pool *pgxpool.Pool, q *model.Queries) Repository {
	return &repo{
		pool: pool,
		q:    q,
		withTx: func(tx pgx.Tx) model.Querier {
			return q.WithTx(tx)
		},
	}
}

// NewRepositoryWithQuerier constructs a stats Repository from any model.Querier (for tests).
func NewRepositoryWithQuerier(q model.Querier) Repository {
	return &repo{q: q}
}

func (r *repo) BeginTx(ctx context.Context) (pgx.Tx, error) {
	if r.pool == nil {
		return nil, dbutil.Wrap(ctx, "stats.BeginTx", ErrPoolNotConfigured)
	}
	tx, err := r.pool.Begin(ctx)
	return dbutil.WrapWithResult(ctx, "stats.BeginTx", tx, err)
}

func (r *repo) WithTx(tx pgx.Tx) Repository {
	if tx == nil || r.withTx == nil {
		return r
	}
	return &repo{
		pool:   r.pool,
		q:      r.withTx(tx),
		withTx: r.withTx,
	}
}

func (r *repo) LockCafeForUpdate(ctx context.Context, cafeID string) error {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "stats.LockCafeForUpdate", ErrInvalidID)
	}
	_, err = r.q.LockCafeForUpdate(ctx, cid)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return dbutil.Wrap(ctx, "stats.LockCafeForUpdate", err)
}

func (r *repo) LockCafeWorkStatsForUpdate(ctx context.Context, cafeID string) ([]byte, error) {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "stats.LockCafeWorkStatsForUpdate", ErrInvalidID)
	}
	raw, err := r.q.LockCafeWorkStatsForUpdate(ctx, cid)
	raw, found, wrapErr := dbutil.WrapNotFound(ctx, "stats.LockCafeWorkStatsForUpdate", raw, err)
	if wrapErr != nil {
		return nil, wrapErr
	}
	if !found {
		return nil, nil
	}
	return raw, nil
}

func (r *repo) ListLiveCheckInsByCafe(ctx context.Context, cafeID string) ([]CheckInRow, error) {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "stats.ListLiveCheckInsByCafe", ErrInvalidID)
	}
	rows, err := r.q.ListLiveCheckInsByCafeForStats(ctx, cid)
	rows, err = dbutil.WrapWithResult(ctx, "stats.ListLiveCheckInsByCafe", rows, err)
	if err != nil {
		return nil, err
	}
	out := make([]CheckInRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapCheckInRow(
			row.ID, row.CafeID, row.UserID, row.Scores, row.MaxStay, row.LikesCount, row.VisitedAt, row.CreatedAt,
		))
	}
	return out, nil
}

func (r *repo) ListLiveCheckInsByCafeAndUser(ctx context.Context, cafeID, userID string) ([]CheckInRow, error) {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "stats.ListLiveCheckInsByCafeAndUser", ErrInvalidID)
	}
	uid, err := parsePgUUID(userID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "stats.ListLiveCheckInsByCafeAndUser", ErrInvalidID)
	}
	rows, err := r.q.ListLiveCheckInsByCafeAndUserForStats(ctx, model.ListLiveCheckInsByCafeAndUserForStatsParams{
		CafeID: cid,
		UserID: uid,
	})
	rows, err = dbutil.WrapWithResult(ctx, "stats.ListLiveCheckInsByCafeAndUser", rows, err)
	if err != nil {
		return nil, err
	}
	out := make([]CheckInRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, mapCheckInRow(
			row.ID, row.CafeID, row.UserID, row.Scores, row.MaxStay, row.LikesCount, row.VisitedAt, row.CreatedAt,
		))
	}
	return out, nil
}

func (r *repo) CountLiveCheckInsByCafe(ctx context.Context, cafeID string) (int, error) {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return 0, dbutil.Wrap(ctx, "stats.CountLiveCheckInsByCafe", ErrInvalidID)
	}
	n, err := r.q.CountLiveCheckInsByCafe(ctx, cid)
	n, err = dbutil.WrapWithResult(ctx, "stats.CountLiveCheckInsByCafe", n, err)
	if err != nil {
		return 0, err
	}
	return int(n), nil
}

func (r *repo) UpdateCafeWorkStats(ctx context.Context, cafeID string, statsJSON []byte) error {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "stats.UpdateCafeWorkStats", ErrInvalidID)
	}
	err = r.q.UpdateCafeWorkStats(ctx, model.UpdateCafeWorkStatsParams{
		Column1: statsJSON,
		ID:      cid,
	})
	return dbutil.Wrap(ctx, "stats.UpdateCafeWorkStats", err)
}

func (r *repo) ListLiveCafeIDs(ctx context.Context) ([]string, error) {
	rows, err := r.q.ListLiveCafeIDs(ctx)
	rows, err = dbutil.WrapWithResult(ctx, "stats.ListLiveCafeIDs", rows, err)
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(rows))
	for _, id := range rows {
		if s := pgUUIDToString(id); s != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

func mapCheckInRow(
	id, cafeID, userID pgtype.UUID,
	scoresRaw []byte,
	maxStay pgtype.Text,
	likesCount int32,
	visitedAt, createdAt pgtype.Timestamptz,
) CheckInRow {
	var scores dto.CheckInScores
	if len(scoresRaw) > 0 {
		_ = util.Unmarshal(scoresRaw, &scores) //nolint:errcheck // corrupt legacy jsonb defaults to empty scores
	}
	var ms *string
	if maxStay.Valid && maxStay.String != "" {
		v := maxStay.String
		ms = &v
	}
	return CheckInRow{
		ID:         pgUUIDToString(id),
		CafeID:     pgUUIDToString(cafeID),
		UserID:     pgUUIDToString(userID),
		Scores:     scores,
		MaxStay:    ms,
		LikesCount: int(likesCount),
		VisitedAt:  visitedAt.Time,
		CreatedAt:  createdAt.Time,
	}
}

func parsePgUUID(raw string) (pgtype.UUID, error) {
	if !validation.IsValidUUID(raw) {
		return pgtype.UUID{}, ErrInvalidID
	}
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, ErrInvalidID
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, nil
}

func pgUUIDToString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

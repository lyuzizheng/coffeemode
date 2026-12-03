// Package checkins provides Postgres data access for the Check-ins domain.
package checkins

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"coffeemode-api/dal/model"
	"coffeemode-api/util/dbutil"
	"coffeemode-api/util/validation"
)

var (
	// ErrInvalidID indicates an invalid UUID was supplied for a required identifier.
	ErrInvalidID = errors.New("invalid check-in, cafe, or user ID")
	// ErrPoolNotConfigured indicates BeginTx or raw query was called without a pgx pool/tx.
	ErrPoolNotConfigured = errors.New("postgres pool not configured")
	// ErrSelfLike indicates the DB trigger rejected a self-like attempt.
	ErrSelfLike = errors.New("self-likes are not allowed")
	// ErrCursorVersionExpired indicates a helpful feed cursor references a stale snapshot version.
	ErrCursorVersionExpired = errors.New("cursor version expired")
)

// InsertRegularCheckInParams holds fields for inserting a non-creation check-in row.
type InsertRegularCheckInParams struct {
	CafeID         string
	UserID         string
	ScoresJSON     []byte
	MaxStay        *string
	Note           *string
	PhotosJSON     []byte
	VisitedAt      *time.Time
	IdempotencyKey *string
}

// LastCheckInRow holds the caller's latest live check-in row for a cafe.
type LastCheckInRow struct {
	ID        string
	Scores    []byte
	MaxStay   *string
	Note      *string
	Photos    []byte
	VisitedAt time.Time
}

// LockedCheckInRow holds a locked check-in row inspected during edit or soft-delete.
type LockedCheckInRow struct {
	ID        string
	CafeID    string
	UserID    string
	Photos    []byte
	DeletedAt *time.Time
}

// CheckInOwnerRow holds minimal ownership/tombstone fields for pre-mutation checks.
type CheckInOwnerRow struct {
	UserID    string
	DeletedAt *time.Time
}

// UpdateCheckInFieldsParams holds selective column updates for PATCH /api/checkins/:id.
type UpdateCheckInFieldsParams struct {
	SetScores  bool
	ScoresJSON []byte

	SetMaxStay bool
	MaxStay    *string

	SetNote bool
	Note    *string

	SetVisitedAt bool
	VisitedAt    time.Time

	SetPhotos  bool
	PhotosJSON []byte
}

// ToggleLikeRow holds the atomic CTE outcome for POST /api/checkins/:id/like.
type ToggleLikeRow struct {
	CheckinCount  int
	InsertedCount int
	DeletedCount  int
	IsAuthor      bool
}

// FeedCursor carries decoded keyset pagination fields for DAL feed queries.
type FeedCursor struct {
	Version   int
	Run       string
	Score     float64
	Likes     *int
	VisitedAt time.Time
	ID        string
}

// FeedRow holds one raw public feed row from Newest or Helpful queries.
type FeedRow struct {
	ID                string
	Scores            []byte
	MaxStay           *string
	Note              *string
	Photos            []byte
	LikesCount        int
	SnapshotScore     *float64
	VisitedAt         time.Time
	LikedByViewer     bool
	OwnedByViewer     bool
	CursorVisitedAt   string
	AuthorHandle      *string
	AuthorDisplayName *string
	AuthorAvatarURL   *string
}

// HelpfulFeedResult holds an over-fetched Helpful page plus the active snapshot run ID (if any).
type HelpfulFeedResult struct {
	Rows  []FeedRow
	RunID string
}

// Repository defines the data-access contract for the Check-ins domain.
type Repository interface {
	BeginTx(ctx context.Context) (pgx.Tx, error)
	WithTx(tx pgx.Tx) Repository

	AcquireAccountWriteLock(ctx context.Context, userID string) error
	AcquireCreateCheckInLock(ctx context.Context, userID, cafeID string) error
	CafeExists(ctx context.Context, cafeID, viewerID string) (bool, error)
	SelectIdempotentCheckIn(ctx context.Context, userID, idempotencyKey string) (string, bool, error)
	SelectRecentCheckIn(ctx context.Context, cafeID, userID string, revisitWindowHours int) (string, bool, error)
	InsertRegularCheckIn(ctx context.Context, params InsertRegularCheckInParams) (string, bool, error)
	SetCheckinPhotos(ctx context.Context, checkinID string, photosJSON []byte) error
	MergeCafeGallery(ctx context.Context, cafeID string, photosJSON []byte) error
	AutoResolveNavigations(ctx context.Context, userID, cafeID string) error

	GetLastCheckInForCafe(ctx context.Context, userID, cafeID string) (*LastCheckInRow, bool, error)

	GetCheckInCafeID(ctx context.Context, checkinID string) (string, bool, error)
	GetCheckInOwner(ctx context.Context, checkinID string) (*CheckInOwnerRow, bool, error)
	LockCafeForUpdate(ctx context.Context, cafeID string) error
	LockCheckInForUpdate(ctx context.Context, checkinID string) (*LockedCheckInRow, bool, error)
	UpdateCheckInFields(ctx context.Context, checkinID string, params UpdateCheckInFieldsParams) error
	RemoveGalleryPhotos(ctx context.Context, cafeID, checkinID string, photoIDs []string) error
	SoftDeleteCheckIn(ctx context.Context, checkinID string) error
	PurgeCafeGalleryBySourceIDs(ctx context.Context, cafeID string, checkinIDs []string) error

	ToggleCheckInLike(ctx context.Context, userID, checkinID string) (*ToggleLikeRow, error)
	GetCheckInLikesCount(ctx context.Context, checkinID string) (int, error)

	QueryNewestFeedPage(ctx context.Context, cafeID, viewerID string, cursor *FeedCursor, pageSize int) ([]FeedRow, error)
	QueryHelpfulFeedPage(ctx context.Context, cafeID, viewerID string, cursor *FeedCursor, pageSize int) (*HelpfulFeedResult, error)
}

type queryRunner interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

type repo struct {
	pool   *pgxpool.Pool
	db     queryRunner
	q      model.Querier
	withTx func(pgx.Tx) model.Querier
}

// NewRepository constructs a checkins Repository backed by pgxpool.Pool and *model.Queries.
func NewRepository(pool *pgxpool.Pool, q *model.Queries) Repository {
	return &repo{
		pool: pool,
		db:   pool,
		q:    q,
		withTx: func(tx pgx.Tx) model.Querier {
			return q.WithTx(tx)
		},
	}
}

func (r *repo) BeginTx(ctx context.Context) (pgx.Tx, error) {
	if r.pool == nil {
		return nil, dbutil.Wrap(ctx, "checkins.BeginTx", ErrPoolNotConfigured)
	}
	tx, err := r.pool.Begin(ctx)
	return dbutil.WrapWithResult(ctx, "checkins.BeginTx", tx, err)
}

func (r *repo) WithTx(tx pgx.Tx) Repository {
	return &repo{
		pool:   r.pool,
		db:     tx,
		q:      r.withTx(tx),
		withTx: r.withTx,
	}
}

func (r *repo) AcquireAccountWriteLock(ctx context.Context, userID string) error {
	if !validation.IsValidUUID(userID) {
		return ErrInvalidID
	}
	err := r.q.AcquireAccountWriteLock(ctx, userID)
	return dbutil.Wrap(ctx, "checkins.AcquireAccountWriteLock", err)
}

func (r *repo) AcquireCreateCheckInLock(ctx context.Context, userID, cafeID string) error {
	if !validation.IsValidUUID(userID) || !validation.IsValidUUID(cafeID) {
		return ErrInvalidID
	}
	err := r.q.AcquireCreateCheckInLock(ctx, model.AcquireCreateCheckInLockParams{
		Column1: userID,
		Column2: cafeID,
	})
	return dbutil.Wrap(ctx, "checkins.AcquireCreateCheckInLock", err)
}

func (r *repo) CafeExists(ctx context.Context, cafeID, viewerID string) (bool, error) {
	pgCafeID, ok := dbutil.ParsePgUUID(cafeID)
	if !ok {
		return false, nil
	}
	if pgViewerID, hasViewer := dbutil.ParsePgUUIDOptional(viewerID); hasViewer {
		_, err := r.q.CafeExistsForViewer(ctx, model.CafeExistsForViewerParams{
			ID:        pgCafeID,
			CreatedBy: pgViewerID,
		})
		_, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.CafeExistsForViewer", true, err)
		return found, wrapErr
	}
	_, err := r.q.CafeExistsPublic(ctx, pgCafeID)
	_, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.CafeExistsPublic", true, err)
	return found, wrapErr
}

func (r *repo) SelectIdempotentCheckIn(ctx context.Context, userID, idempotencyKey string) (string, bool, error) {
	pgUserID, okUser := dbutil.ParsePgUUID(userID)
	pgKey, okKey := dbutil.ParsePgUUID(idempotencyKey)
	if !okUser || !okKey {
		return "", false, ErrInvalidID
	}
	id, err := r.q.SelectIdempotentCheckIn(ctx, model.SelectIdempotentCheckInParams{
		UserID:         pgUserID,
		IdempotencyKey: pgKey,
	})
	rawID, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.SelectIdempotentCheckIn", id, err)
	if wrapErr != nil || !found {
		return "", false, wrapErr
	}
	return dbutil.UUIDString(rawID), true, nil
}

func (r *repo) SelectRecentCheckIn(ctx context.Context, cafeID, userID string, revisitWindowHours int) (string, bool, error) {
	pgCafeID, okCafe := dbutil.ParsePgUUID(cafeID)
	pgUserID, okUser := dbutil.ParsePgUUID(userID)
	if !okCafe || !okUser {
		return "", false, ErrInvalidID
	}
	id, err := r.q.SelectRecentCheckIn(ctx, model.SelectRecentCheckInParams{
		CafeID:  pgCafeID,
		UserID:  pgUserID,
		Column3: clampNonNegInt32(revisitWindowHours),
	})
	rawID, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.SelectRecentCheckIn", id, err)
	if wrapErr != nil || !found {
		return "", false, wrapErr
	}
	return dbutil.UUIDString(rawID), true, nil
}

func (r *repo) InsertRegularCheckIn(ctx context.Context, params InsertRegularCheckInParams) (string, bool, error) {
	pgCafeID, okCafe := dbutil.ParsePgUUID(params.CafeID)
	pgUserID, okUser := dbutil.ParsePgUUID(params.UserID)
	if !okCafe || !okUser {
		return "", false, ErrInvalidID
	}
	var pgKey pgtype.UUID
	if params.IdempotencyKey != nil && *params.IdempotencyKey != "" {
		parsedKey, okKey := dbutil.ParsePgUUID(*params.IdempotencyKey)
		if !okKey {
			return "", false, ErrInvalidID
		}
		pgKey = parsedKey
	}

	id, err := r.q.InsertRegularCheckIn(ctx, model.InsertRegularCheckInParams{
		CafeID:         pgCafeID,
		UserID:         pgUserID,
		Column3:        params.ScoresJSON,
		Column4:        params.PhotosJSON,
		MaxStay:        dbutil.TextFromPtr(params.MaxStay),
		Note:           dbutil.TextFromPtr(params.Note),
		VisitedAt:      dbutil.TimestamptzFromPtr(params.VisitedAt),
		IdempotencyKey: pgKey,
	})
	rawID, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.InsertRegularCheckIn", id, err)
	if wrapErr != nil || !found {
		return "", false, wrapErr
	}
	return dbutil.UUIDString(rawID), true, nil
}

func (r *repo) SetCheckinPhotos(ctx context.Context, checkinID string, photosJSON []byte) error {
	pgID, ok := dbutil.ParsePgUUID(checkinID)
	if !ok {
		return ErrInvalidID
	}
	err := r.q.SetCheckinPhotos(ctx, model.SetCheckinPhotosParams{
		ID:      pgID,
		Column2: photosJSON,
	})
	return dbutil.Wrap(ctx, "checkins.SetCheckinPhotos", err)
}

func (r *repo) AutoResolveNavigations(ctx context.Context, userID, cafeID string) error {
	pgUserID, okUser := dbutil.ParsePgUUID(userID)
	pgCafeID, okCafe := dbutil.ParsePgUUID(cafeID)
	if !okUser || !okCafe {
		return ErrInvalidID
	}
	err := r.q.AutoResolveNavigations(ctx, model.AutoResolveNavigationsParams{
		UserID: pgUserID,
		CafeID: pgCafeID,
	})
	return dbutil.Wrap(ctx, "checkins.AutoResolveNavigations", err)
}

func (r *repo) GetLastCheckInForCafe(ctx context.Context, userID, cafeID string) (*LastCheckInRow, bool, error) {
	pgUserID, okUser := dbutil.ParsePgUUID(userID)
	pgCafeID, okCafe := dbutil.ParsePgUUID(cafeID)
	if !okUser || !okCafe {
		return nil, false, nil
	}
	row, err := r.q.GetLastCheckInForCafe(ctx, model.GetLastCheckInForCafeParams{
		UserID: pgUserID,
		CafeID: pgCafeID,
	})
	res, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.GetLastCheckInForCafe", row, err)
	if wrapErr != nil || !found {
		return nil, false, wrapErr
	}
	return &LastCheckInRow{
		ID:        dbutil.UUIDString(res.ID),
		Scores:    res.Scores,
		MaxStay:   dbutil.TextPtr(res.MaxStay),
		Note:      dbutil.TextPtr(res.Note),
		Photos:    res.Photos,
		VisitedAt: res.VisitedAt.Time.UTC(),
	}, true, nil
}

func clampNonNegInt32(v int) int32 {
	if v <= 0 {
		return 0
	}
	if v > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(v) //nolint:gosec // explicitly clamped to [0, math.MaxInt32]
}

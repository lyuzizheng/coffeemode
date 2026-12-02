// Package checkins provides Postgres data access for the Check-ins domain.
package checkins

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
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
	pgCafeID, ok := parsePgUUID(cafeID)
	if !ok {
		return false, nil
	}
	if pgViewerID, hasViewer := parsePgUUIDOptional(viewerID); hasViewer {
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
	pgUserID, okUser := parsePgUUID(userID)
	pgKey, okKey := parsePgUUID(idempotencyKey)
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
	return uuidString(rawID), true, nil
}

func (r *repo) SelectRecentCheckIn(ctx context.Context, cafeID, userID string, revisitWindowHours int) (string, bool, error) {
	pgCafeID, okCafe := parsePgUUID(cafeID)
	pgUserID, okUser := parsePgUUID(userID)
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
	return uuidString(rawID), true, nil
}

func (r *repo) InsertRegularCheckIn(ctx context.Context, params InsertRegularCheckInParams) (string, bool, error) {
	pgCafeID, okCafe := parsePgUUID(params.CafeID)
	pgUserID, okUser := parsePgUUID(params.UserID)
	if !okCafe || !okUser {
		return "", false, ErrInvalidID
	}
	var pgKey pgtype.UUID
	if params.IdempotencyKey != nil && *params.IdempotencyKey != "" {
		parsedKey, okKey := parsePgUUID(*params.IdempotencyKey)
		if !okKey {
			return "", false, ErrInvalidID
		}
		pgKey = parsedKey
	}
	var pgVisited pgtype.Timestamptz
	if params.VisitedAt != nil {
		pgVisited = pgtype.Timestamptz{Time: params.VisitedAt.UTC(), Valid: true}
	}

	id, err := r.q.InsertRegularCheckIn(ctx, model.InsertRegularCheckInParams{
		CafeID:         pgCafeID,
		UserID:         pgUserID,
		Column3:        params.ScoresJSON,
		Column4:        params.PhotosJSON,
		MaxStay:        textFromPtr(params.MaxStay),
		Note:           textFromPtr(params.Note),
		VisitedAt:      pgVisited,
		IdempotencyKey: pgKey,
	})
	rawID, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.InsertRegularCheckIn", id, err)
	if wrapErr != nil || !found {
		return "", false, wrapErr
	}
	return uuidString(rawID), true, nil
}

func (r *repo) SetCheckinPhotos(ctx context.Context, checkinID string, photosJSON []byte) error {
	pgID, ok := parsePgUUID(checkinID)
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
	pgUserID, okUser := parsePgUUID(userID)
	pgCafeID, okCafe := parsePgUUID(cafeID)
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
	pgUserID, okUser := parsePgUUID(userID)
	pgCafeID, okCafe := parsePgUUID(cafeID)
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
		ID:        uuidString(res.ID),
		Scores:    res.Scores,
		MaxStay:   textPtr(res.MaxStay),
		Note:      textPtr(res.Note),
		Photos:    res.Photos,
		VisitedAt: res.VisitedAt.Time.UTC(),
	}, true, nil
}

func (r *repo) GetCheckInCafeID(ctx context.Context, checkinID string) (string, bool, error) {
	pgID, ok := parsePgUUID(checkinID)
	if !ok {
		return "", false, ErrInvalidID
	}
	cafeID, err := r.q.GetCheckInCafeID(ctx, pgID)
	res, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.GetCheckInCafeID", cafeID, err)
	if wrapErr != nil || !found {
		return "", false, wrapErr
	}
	return uuidString(res), true, nil
}

func (r *repo) LockCafeForUpdate(ctx context.Context, cafeID string) error {
	pgID, ok := parsePgUUID(cafeID)
	if !ok {
		return ErrInvalidID
	}
	_, err := r.q.LockCafeForUpdate(ctx, pgID)
	_, _, wrapErr := dbutil.WrapNotFound(ctx, "checkins.LockCafeForUpdate", true, err)
	return wrapErr
}

func (r *repo) LockCheckInForUpdate(ctx context.Context, checkinID string) (*LockedCheckInRow, bool, error) {
	pgID, ok := parsePgUUID(checkinID)
	if !ok {
		return nil, false, ErrInvalidID
	}
	row, err := r.q.LockCheckInForUpdate(ctx, pgID)
	res, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.LockCheckInForUpdate", row, err)
	if wrapErr != nil || !found {
		return nil, false, wrapErr
	}
	var deletedAt *time.Time
	if res.DeletedAt.Valid {
		t := res.DeletedAt.Time.UTC()
		deletedAt = &t
	}
	return &LockedCheckInRow{
		ID:        uuidString(res.ID),
		CafeID:    uuidString(res.CafeID),
		UserID:    uuidString(res.UserID),
		Photos:    res.Photos,
		DeletedAt: deletedAt,
	}, true, nil
}

func (r *repo) RemoveGalleryPhotos(ctx context.Context, cafeID, checkinID string, photoIDs []string) error {
	if len(photoIDs) == 0 {
		return nil
	}
	pgCafeID, okCafe := parsePgUUID(cafeID)
	if !okCafe || !validation.IsValidUUID(checkinID) {
		return ErrInvalidID
	}
	err := r.q.RemoveGalleryPhotos(ctx, model.RemoveGalleryPhotosParams{
		ID:      pgCafeID,
		Column2: checkinID,
		Column3: photoIDs,
	})
	return dbutil.Wrap(ctx, "checkins.RemoveGalleryPhotos", err)
}

func (r *repo) SoftDeleteCheckIn(ctx context.Context, checkinID string) error {
	pgID, ok := parsePgUUID(checkinID)
	if !ok {
		return ErrInvalidID
	}
	err := r.q.SoftDeleteCheckIn(ctx, pgID)
	return dbutil.Wrap(ctx, "checkins.SoftDeleteCheckIn", err)
}

func (r *repo) PurgeCafeGalleryBySourceIDs(ctx context.Context, cafeID string, checkinIDs []string) error {
	if len(checkinIDs) == 0 {
		return nil
	}
	pgCafeID, ok := parsePgUUID(cafeID)
	if !ok {
		return ErrInvalidID
	}
	err := r.q.PurgeCafeGalleryBySourceIDs(ctx, model.PurgeCafeGalleryBySourceIDsParams{
		ID:      pgCafeID,
		Column2: checkinIDs,
	})
	return dbutil.Wrap(ctx, "checkins.PurgeCafeGalleryBySourceIDs", err)
}

func (r *repo) GetCheckInLikesCount(ctx context.Context, checkinID string) (int, error) {
	pgID, ok := parsePgUUID(checkinID)
	if !ok {
		return 0, ErrInvalidID
	}
	count, err := r.q.GetCheckInLikesCount(ctx, pgID)
	res, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.GetCheckInLikesCount", count, err)
	if wrapErr != nil || !found {
		return 0, wrapErr
	}
	return int(res), nil
}

func parsePgUUID(raw string) (pgtype.UUID, bool) {
	if !validation.IsValidUUID(raw) {
		return pgtype.UUID{}, false
	}
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, false
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, true
}

func parsePgUUIDOptional(raw string) (pgtype.UUID, bool) {
	if raw == "" {
		return pgtype.UUID{}, false
	}
	return parsePgUUID(raw)
}

func uuidString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

func textPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	s := t.String
	return &s
}

func textFromPtr(p *string) pgtype.Text {
	if p == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *p, Valid: true}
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

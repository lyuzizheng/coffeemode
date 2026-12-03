// Package cafes provides Postgres + PostGIS data access for the Cafes domain.
package cafes

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"coffeemode-api/dal/model"
	"coffeemode-api/util/dbutil"
)

var (
	// ErrInvalidID indicates an invalid UUID was supplied for a required identifier.
	ErrInvalidID = errors.New("invalid cafe or user ID")
	// ErrPoolNotConfigured indicates BeginTx or raw query was called without a pgx pool/tx.
	ErrPoolNotConfigured = errors.New("postgres pool not configured")
	// ErrUniqueViolation indicates a Postgres 23505 unique constraint violation.
	ErrUniqueViolation = errors.New("unique constraint violation")
)

// NearbyCafesParams configures a PostGIS nearby cafes query.
type NearbyCafesParams struct {
	Lat      float64
	Lng      float64
	RadiusKm float64
	Limit    int
	ViewerID string
}

// NearbyCafeRow holds a raw nearby cafe row returned by PostGIS.
type NearbyCafeRow struct {
	ID           string
	Name         string
	Lat          float64
	Lng          float64
	Address      *string
	City         *string
	TZ           *string
	OpeningHours []byte
	PriceRange   *int
	WorkStats    []byte
	Cover        *string
	CreatedBy    *string
	Visibility   string
	DistanceM    float64
}

// CafeDetailRow holds a raw single-cafe row with optional consented author projection.
type CafeDetailRow struct {
	ID                string
	Name              string
	Lat               float64
	Lng               float64
	Address           *string
	City              *string
	Description       *string
	Gallery           []byte
	OpeningHours      []byte
	TZ                *string
	Cover             *string
	PriceRange        *int
	GooglePlaceID     *string
	ApplePOIID        *string
	WorkStats         []byte
	Source            string
	CreatedBy         *string
	Visibility        string
	CreatedAt         time.Time
	UpdatedAt         time.Time
	AuthorHandle      *string
	AuthorDisplayName *string
	AuthorAvatarURL   *string
}

// CafeLocation holds WGS-84 coordinates for a cafe (including tombstones).
type CafeLocation struct {
	Lat float64
	Lng float64
}

// SitemapRow holds one public live cafe's id and lastmod timestamp.
type SitemapRow struct {
	ID      string
	Lastmod time.Time
}

// InsertCafeParams holds fields for inserting a new cafe row.
type InsertCafeParams struct {
	Name          string
	Lat           float64
	Lng           float64
	Address       *string
	City          *string
	TZ            string
	OpeningHours  []byte
	PriceRange    *int
	GooglePlaceID *string
	ApplePOIID    *string
	CreatedBy     string
}

// InsertFirstCheckinParams holds fields for inserting the creation check-in row.
type InsertFirstCheckinParams struct {
	CafeID     string
	UserID     string
	ScoresJSON []byte
	MaxStay    string
	Note       string
	PhotosJSON []byte
	VisitedAt  *time.Time
}

// CafeDeleteLockRow holds the locked cafe row inspected during deletion.
type CafeDeleteLockRow struct {
	ID        string
	CreatedBy *string
	DeletedAt *time.Time
}

// CallerCheckinRow holds a locked caller check-in id and raw photos JSON.
type CallerCheckinRow struct {
	ID     string
	Photos []byte
}

// CafeVisibilityRow holds the fields inspected when toggling cafe visibility.
type CafeVisibilityRow struct {
	ID         string
	CreatedBy  *string
	Visibility string
	DeletedAt  *time.Time
}

// Repository defines the data-access contract for the Cafes domain.
type Repository interface {
	BeginTx(ctx context.Context) (pgx.Tx, error)
	WithTx(tx pgx.Tx) Repository

	ListCafesNearby(ctx context.Context, params NearbyCafesParams) ([]NearbyCafeRow, error)
	GetCafe(ctx context.Context, id string) (*CafeDetailRow, bool, error)
	CafeExists(ctx context.Context, id, viewerID string) (bool, error)
	GetCafeLocation(ctx context.Context, id, viewerID string) (*CafeLocation, bool, error)
	ListCafeSitemapEntries(ctx context.Context) ([]SitemapRow, error)

	FindByExternalID(ctx context.Context, googlePlaceID, applePOIID *string) (string, bool, error)
	AcquireAccountWriteLock(ctx context.Context, userID string) error
	InsertCafe(ctx context.Context, params InsertCafeParams) (string, error)
	InsertFirstCheckin(ctx context.Context, params InsertFirstCheckinParams) (string, error)
	SetCheckinPhotos(ctx context.Context, checkinID string, photosJSON []byte) error
	MergeCafeGallery(ctx context.Context, cafeID string, photosJSON []byte) error
	AutoResolveNavigations(ctx context.Context, userID, cafeID string) error

	LockCafeForDelete(ctx context.Context, cafeID string) (*CafeDeleteLockRow, bool, error)
	CountOtherUsersLiveCheckins(ctx context.Context, cafeID, userID string) (int, error)
	LockCallerLiveCheckins(ctx context.Context, cafeID, userID string) ([]CallerCheckinRow, error)
	SoftDeleteCallerCheckins(ctx context.Context, cafeID, userID string) error
	PurgeCafeGalleryBySourceIDs(ctx context.Context, cafeID string, checkinIDs []string) error
	TransferCafeOwnership(ctx context.Context, cafeID, newOwnerID, prevOwnerID string) error

	GetCafeVisibilityRow(ctx context.Context, cafeID string) (*CafeVisibilityRow, bool, error)
	UpdateCafeVisibility(ctx context.Context, cafeID, userID, visibility string) (int64, error)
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

// NewRepository constructs a cafes Repository backed by pgxpool.Pool and *model.Queries.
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
		return nil, dbutil.Wrap(ctx, "cafes.BeginTx", ErrPoolNotConfigured)
	}
	tx, err := r.pool.Begin(ctx)
	return dbutil.WrapWithResult(ctx, "cafes.BeginTx", tx, err)
}

func (r *repo) WithTx(tx pgx.Tx) Repository {
	if tx == nil || r.withTx == nil {
		return r
	}
	return &repo{
		pool:   r.pool,
		db:     tx,
		q:      r.withTx(tx),
		withTx: r.withTx,
	}
}

func (r *repo) CafeExists(ctx context.Context, id, viewerID string) (bool, error) {
	cid, ok := dbutil.ParsePgUUIDOptional(id)
	if !ok {
		return false, nil
	}
	if vid, hasViewer := dbutil.ParsePgUUIDOptional(viewerID); hasViewer {
		_, err := r.q.CafeExistsForViewer(ctx, model.CafeExistsForViewerParams{
			ID:        cid,
			CreatedBy: vid,
		})
		_, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.CafeExistsForViewer", int32(1), err)
		return found, wrapErr
	}
	_, err := r.q.CafeExistsPublic(ctx, cid)
	_, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.CafeExistsPublic", int32(1), err)
	return found, wrapErr
}

func (r *repo) ListCafeSitemapEntries(ctx context.Context) ([]SitemapRow, error) {
	rows, err := r.q.ListCafeSitemapEntries(ctx)
	rows, err = dbutil.WrapWithResult(ctx, "cafes.ListCafeSitemapEntries", rows, err)
	if err != nil {
		return nil, err
	}
	out := make([]SitemapRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, SitemapRow{
			ID:      dbutil.UUIDString(row.ID),
			Lastmod: row.Lastmod.Time.UTC(),
		})
	}
	return out, nil
}

func (r *repo) FindByExternalID(ctx context.Context, googlePlaceID, applePOIID *string) (string, bool, error) {
	id, err := r.q.FindCafeByExternalID(ctx, model.FindCafeByExternalIDParams{
		GooglePlaceID: dbutil.TextFromPtr(googlePlaceID),
		ApplePoiID:    dbutil.TextFromPtr(applePOIID),
	})
	id, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.FindByExternalID", id, err)
	if wrapErr != nil || !found {
		return "", false, wrapErr
	}
	return dbutil.UUIDString(id), true, nil
}

func (r *repo) AcquireAccountWriteLock(ctx context.Context, userID string) error {
	err := r.q.AcquireAccountWriteLock(ctx, userID)
	return dbutil.Wrap(ctx, "cafes.AcquireAccountWriteLock", err)
}

func (r *repo) InsertFirstCheckin(ctx context.Context, params InsertFirstCheckinParams) (string, error) {
	cid, err := parseRequiredUUID(params.CafeID)
	if err != nil {
		return "", dbutil.Wrap(ctx, "cafes.InsertFirstCheckin", ErrInvalidID)
	}
	uid, err := parseRequiredUUID(params.UserID)
	if err != nil {
		return "", dbutil.Wrap(ctx, "cafes.InsertFirstCheckin", ErrInvalidID)
	}
	id, err := r.q.InsertFirstCheckin(ctx, model.InsertFirstCheckinParams{
		CafeID:    cid,
		UserID:    uid,
		Column3:   params.ScoresJSON,
		MaxStay:   pgtype.Text{String: params.MaxStay, Valid: params.MaxStay != ""},
		Note:      pgtype.Text{String: params.Note, Valid: params.Note != ""},
		Column6:   params.PhotosJSON,
		VisitedAt: dbutil.TimestamptzFromPtr(params.VisitedAt),
	})
	id, err = dbutil.WrapWithResult(ctx, "cafes.InsertFirstCheckin", id, err)
	if err != nil {
		return "", err
	}
	return dbutil.UUIDString(id), nil
}

func (r *repo) SetCheckinPhotos(ctx context.Context, checkinID string, photosJSON []byte) error {
	id, err := parseRequiredUUID(checkinID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.SetCheckinPhotos", ErrInvalidID)
	}
	err = r.q.SetCheckinPhotos(ctx, model.SetCheckinPhotosParams{
		ID:      id,
		Column2: photosJSON,
	})
	return dbutil.Wrap(ctx, "cafes.SetCheckinPhotos", err)
}

func (r *repo) AutoResolveNavigations(ctx context.Context, userID, cafeID string) error {
	uid, err := parseRequiredUUID(userID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.AutoResolveNavigations", ErrInvalidID)
	}
	cid, err := parseRequiredUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.AutoResolveNavigations", ErrInvalidID)
	}
	err = r.q.AutoResolveNavigations(ctx, model.AutoResolveNavigationsParams{
		UserID: uid,
		CafeID: cid,
	})
	return dbutil.Wrap(ctx, "cafes.AutoResolveNavigations", err)
}

func parseRequiredUUID(raw string) (pgtype.UUID, error) {
	id, ok := dbutil.ParsePgUUIDOptional(raw)
	if !ok {
		return pgtype.UUID{}, ErrInvalidID
	}
	return id, nil
}

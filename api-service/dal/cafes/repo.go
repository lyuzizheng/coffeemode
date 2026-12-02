// Package cafes provides Postgres + PostGIS data access for the Cafes domain.
package cafes

import (
	"context"
	"errors"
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

const pgCodeUniqueViolation = "23505"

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
	UpdateCafeVisibility(ctx context.Context, cafeID, visibility string) error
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
	cid, ok := parsePgUUIDOptional(id)
	if !ok {
		return false, nil
	}
	if vid, hasViewer := parsePgUUIDOptional(viewerID); hasViewer {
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
			ID:      pgUUIDToString(row.ID),
			Lastmod: row.Lastmod.Time.UTC(),
		})
	}
	return out, nil
}

func (r *repo) FindByExternalID(ctx context.Context, googlePlaceID, applePOIID *string) (string, bool, error) {
	id, err := r.q.FindCafeByExternalID(ctx, model.FindCafeByExternalIDParams{
		GooglePlaceID: toPgText(googlePlaceID),
		ApplePoiID:    toPgText(applePOIID),
	})
	id, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.FindByExternalID", id, err)
	if wrapErr != nil || !found {
		return "", false, wrapErr
	}
	return pgUUIDToString(id), true, nil
}

func (r *repo) AcquireAccountWriteLock(ctx context.Context, userID string) error {
	err := r.q.AcquireAccountWriteLock(ctx, userID)
	return dbutil.Wrap(ctx, "cafes.AcquireAccountWriteLock", err)
}

func (r *repo) InsertFirstCheckin(ctx context.Context, params InsertFirstCheckinParams) (string, error) {
	cid, err := parsePgUUID(params.CafeID)
	if err != nil {
		return "", dbutil.Wrap(ctx, "cafes.InsertFirstCheckin", ErrInvalidID)
	}
	uid, err := parsePgUUID(params.UserID)
	if err != nil {
		return "", dbutil.Wrap(ctx, "cafes.InsertFirstCheckin", ErrInvalidID)
	}
	var visited pgtype.Timestamptz
	if params.VisitedAt != nil {
		visited = pgtype.Timestamptz{Time: params.VisitedAt.UTC(), Valid: true}
	}
	id, err := r.q.InsertFirstCheckin(ctx, model.InsertFirstCheckinParams{
		CafeID:    cid,
		UserID:    uid,
		Column3:   params.ScoresJSON,
		MaxStay:   pgtype.Text{String: params.MaxStay, Valid: params.MaxStay != ""},
		Note:      pgtype.Text{String: params.Note, Valid: params.Note != ""},
		Column6:   params.PhotosJSON,
		VisitedAt: visited,
	})
	id, err = dbutil.WrapWithResult(ctx, "cafes.InsertFirstCheckin", id, err)
	if err != nil {
		return "", err
	}
	return pgUUIDToString(id), nil
}

func (r *repo) SetCheckinPhotos(ctx context.Context, checkinID string, photosJSON []byte) error {
	id, err := parsePgUUID(checkinID)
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
	uid, err := parsePgUUID(userID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.AutoResolveNavigations", ErrInvalidID)
	}
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.AutoResolveNavigations", ErrInvalidID)
	}
	err = r.q.AutoResolveNavigations(ctx, model.AutoResolveNavigationsParams{
		UserID: uid,
		CafeID: cid,
	})
	return dbutil.Wrap(ctx, "cafes.AutoResolveNavigations", err)
}

func (r *repo) LockCafeForDelete(ctx context.Context, cafeID string) (*CafeDeleteLockRow, bool, error) {
	cid, ok := parsePgUUIDOptional(cafeID)
	if !ok {
		return nil, false, nil
	}
	row, err := r.q.LockCafeForDelete(ctx, cid)
	row, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.LockCafeForDelete", row, err)
	if wrapErr != nil || !found {
		return nil, false, wrapErr
	}
	return &CafeDeleteLockRow{
		ID:        pgUUIDToString(row.ID),
		CreatedBy: pgUUIDToPtr(row.CreatedBy),
		DeletedAt: pgTimestamptzToPtr(row.DeletedAt),
	}, true, nil
}

func (r *repo) CountOtherUsersLiveCheckins(ctx context.Context, cafeID, userID string) (int, error) {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return 0, dbutil.Wrap(ctx, "cafes.CountOtherUsersLiveCheckins", ErrInvalidID)
	}
	uid, err := parsePgUUID(userID)
	if err != nil {
		return 0, dbutil.Wrap(ctx, "cafes.CountOtherUsersLiveCheckins", ErrInvalidID)
	}
	n, err := r.q.CountOtherUsersLiveCheckins(ctx, model.CountOtherUsersLiveCheckinsParams{
		CafeID: cid,
		UserID: uid,
	})
	n, err = dbutil.WrapWithResult(ctx, "cafes.CountOtherUsersLiveCheckins", n, err)
	return int(n), err
}

func (r *repo) LockCallerLiveCheckins(ctx context.Context, cafeID, userID string) ([]CallerCheckinRow, error) {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "cafes.LockCallerLiveCheckins", ErrInvalidID)
	}
	uid, err := parsePgUUID(userID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "cafes.LockCallerLiveCheckins", ErrInvalidID)
	}
	rows, err := r.q.LockCallerLiveCheckins(ctx, model.LockCallerLiveCheckinsParams{
		CafeID: cid,
		UserID: uid,
	})
	rows, err = dbutil.WrapWithResult(ctx, "cafes.LockCallerLiveCheckins", rows, err)
	if err != nil {
		return nil, err
	}
	out := make([]CallerCheckinRow, 0, len(rows))
	for _, row := range rows {
		out = append(out, CallerCheckinRow{
			ID:     pgUUIDToString(row.ID),
			Photos: row.Photos,
		})
	}
	return out, nil
}

func (r *repo) SoftDeleteCallerCheckins(ctx context.Context, cafeID, userID string) error {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.SoftDeleteCallerCheckins", ErrInvalidID)
	}
	uid, err := parsePgUUID(userID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.SoftDeleteCallerCheckins", ErrInvalidID)
	}
	err = r.q.SoftDeleteCallerCheckins(ctx, model.SoftDeleteCallerCheckinsParams{
		CafeID: cid,
		UserID: uid,
	})
	return dbutil.Wrap(ctx, "cafes.SoftDeleteCallerCheckins", err)
}

func (r *repo) PurgeCafeGalleryBySourceIDs(ctx context.Context, cafeID string, checkinIDs []string) error {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.PurgeCafeGalleryBySourceIDs", ErrInvalidID)
	}
	err = r.q.PurgeCafeGalleryBySourceIDs(ctx, model.PurgeCafeGalleryBySourceIDsParams{
		ID:      cid,
		Column2: checkinIDs,
	})
	return dbutil.Wrap(ctx, "cafes.PurgeCafeGalleryBySourceIDs", err)
}

func (r *repo) TransferCafeOwnership(ctx context.Context, cafeID, newOwnerID, prevOwnerID string) error {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.TransferCafeOwnership", ErrInvalidID)
	}
	newUID, err := parsePgUUID(newOwnerID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.TransferCafeOwnership", ErrInvalidID)
	}
	prevUID, err := parsePgUUID(prevOwnerID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.TransferCafeOwnership", ErrInvalidID)
	}
	err = r.q.TransferCafeOwnership(ctx, model.TransferCafeOwnershipParams{
		ID:          cid,
		CreatedBy:   newUID,
		CreatedBy_2: prevUID,
	})
	return dbutil.Wrap(ctx, "cafes.TransferCafeOwnership", err)
}

func (r *repo) GetCafeVisibilityRow(ctx context.Context, cafeID string) (*CafeVisibilityRow, bool, error) {
	cid, ok := parsePgUUIDOptional(cafeID)
	if !ok {
		return nil, false, nil
	}
	row, err := r.q.GetCafeVisibilityRow(ctx, cid)
	row, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.GetCafeVisibilityRow", row, err)
	if wrapErr != nil || !found {
		return nil, false, wrapErr
	}
	return &CafeVisibilityRow{
		ID:         pgUUIDToString(row.ID),
		CreatedBy:  pgUUIDToPtr(row.CreatedBy),
		Visibility: row.Visibility,
		DeletedAt:  pgTimestamptzToPtr(row.DeletedAt),
	}, true, nil
}

func (r *repo) UpdateCafeVisibility(ctx context.Context, cafeID, visibility string) error {
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.UpdateCafeVisibility", ErrInvalidID)
	}
	err = r.q.UpdateCafeVisibility(ctx, model.UpdateCafeVisibilityParams{
		ID:         cid,
		Visibility: visibility,
	})
	return dbutil.Wrap(ctx, "cafes.UpdateCafeVisibility", err)
}

func parsePgUUID(raw string) (pgtype.UUID, error) {
	id, ok := parsePgUUIDOptional(raw)
	if !ok {
		return pgtype.UUID{}, ErrInvalidID
	}
	return id, nil
}

func parsePgUUIDOptional(raw string) (pgtype.UUID, bool) {
	if !validation.IsValidUUID(raw) {
		return pgtype.UUID{}, false
	}
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, false
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, true
}

func pgUUIDToString(u pgtype.UUID) string {
	if !u.Valid {
		return ""
	}
	return uuid.UUID(u.Bytes).String()
}

func pgUUIDToPtr(u pgtype.UUID) *string {
	if !u.Valid {
		return nil
	}
	s := uuid.UUID(u.Bytes).String()
	return &s
}

func pgTextToPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	s := t.String
	return &s
}

func pgInt2ToPtr(n pgtype.Int2) *int {
	if !n.Valid {
		return nil
	}
	v := int(n.Int16)
	return &v
}

func pgTimestamptzToPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

func toPgText(s *string) pgtype.Text {
	if s == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *s, Valid: true}
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgCodeUniqueViolation
}

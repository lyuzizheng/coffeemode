// Package profile provides Postgres persistence for user profiles, public identity,
// paginated profile lists, GDPR export, and atomic account deletion.
package profile

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"coffeemode-api/common/errs"
	"coffeemode-api/dal/model"
	"coffeemode-api/util/cities"
	"coffeemode-api/util/dbutil"
)

// ErrUniqueViolation indicates a Postgres 23505 unique constraint violation.
var ErrUniqueViolation = errors.New("unique violation")

// ProfileRow is the canonical profile row returned by reads and updates.
type ProfileRow struct {
	ID                    string
	DisplayName           string
	AvatarURL             *string
	CurrentCity           string
	CurrentCityName       *string
	HasLastLocation       bool
	LastLat               float64
	LastLng               float64
	Onboarded             bool
	CreatedAt             time.Time
	ShowPublicIdentity    bool
	PublicHandle          *string
	IdentityConsentedAt   *time.Time
	PublicHandleChangedAt *time.Time
}

// IdentityRow holds the public identity columns of a profile row.
type IdentityRow struct {
	ID                    string
	DisplayName           string
	ShowPublicIdentity    bool
	PublicHandle          *string
	IdentityConsentedAt   *time.Time
	PublicHandleChangedAt *time.Time
}

// StatsRow holds the user's distinct cafe and check-in counts.
type StatsRow struct {
	CafesCount    int
	CheckinsCount int
}

// UpdateFields holds the validated fields for UpdateProfile.
type UpdateFields struct {
	DisplayName        *string
	CurrentCity        *string
	CurrentCityNameSet bool
	CurrentCityName    *string
	Onboarded          *bool
	LastLat            *float64
	LastLng            *float64
}

// UpdateIdentityParams holds the new identity values for UpdateProfileIdentity.
type UpdateIdentityParams struct {
	UserID                string
	ShowPublicIdentity    bool
	PublicHandle          *string
	IdentityConsentedAt   *time.Time
	PublicHandleChangedAt *time.Time
}

// AccountScopeRow maps a locked cafe to an optional live check-in owned by the user.
type AccountScopeRow struct {
	CafeID    string
	CheckinID *string
}

// Cursor represents a decoded (visitedAt, id) keyset pagination cursor.
type Cursor struct {
	VisitedAt string
	ID        string
}

// UserCafeRow is one row from GetUserCafes.
type UserCafeRow struct {
	ID              string
	Name            string
	City            string
	Cover           *string
	LastVisitedAt   time.Time
	CursorVisitedAt string
	CheckinsCount   int
	IsCreation      bool
	Visibility      string
}

// UserCheckInRow is one row from GetUserCheckIns.
type UserCheckInRow struct {
	ID              string
	CafeID          string
	CafeName        string
	CafeCity        string
	CafeIsDeleted   bool
	VisitedAt       time.Time
	CursorVisitedAt string
	ScoresJSON      []byte
	MaxStay         *string
	LikesCount      int
	Note            *string
	PhotosJSON      []byte
	IsCreation      bool
}

// ExportData holds all raw rows needed to build ProfileExportBundle.
type ExportData struct {
	Profile       *ProfileRow
	CheckIns      []model.ListExportCheckInsRow
	CafesCreated  []model.ListExportCafesCreatedRow
	Navigations   []model.ListExportNavigationsRow
	CheckInLikes  []model.ListExportCheckInLikesRow
	UploadIntents []model.ListExportImageUploadIntentsRow
}

// Repository defines all Postgres operations for the profile domain.
type Repository interface {
	BeginTx(ctx context.Context) (pgx.Tx, error)
	WithTx(tx pgx.Tx) Repository

	GetProfile(ctx context.Context, userID string) (*ProfileRow, bool, error)
	GetUserStats(ctx context.Context, userID string) (StatsRow, error)
	UpdateProfile(ctx context.Context, userID string, fields UpdateFields) (*ProfileRow, bool, error)

	ListUserCafes(ctx context.Context, userID, viewerID string, limit int, cursor *Cursor) ([]UserCafeRow, error)
	ListUserCheckIns(ctx context.Context, userID string, limit int, cursor *Cursor) ([]UserCheckInRow, error)
	GetExportData(ctx context.Context, userID string) (*ExportData, error)

	GetProfileIdentity(ctx context.Context, userID string) (*IdentityRow, bool, error)
	IsPublicHandleTakenByOther(ctx context.Context, handle, userID string) (bool, error)
	IsPublicHandleTaken(ctx context.Context, handle string) (bool, error)
	UpdateProfileIdentity(ctx context.Context, params UpdateIdentityParams) (*IdentityRow, error)

	AcquireAccountWriteLock(ctx context.Context, userID string) error
	LockAccountScope(ctx context.Context, userID string) ([]AccountScopeRow, error)
	TombstoneUserCheckIns(ctx context.Context, userID string) ([][]byte, error)
	PurgeCafeGalleryBySourceIDs(ctx context.Context, cafeID string, checkinIDs []string) error
	TransferUserCafesToService(ctx context.Context, userID, serviceAccountID string) (int64, error)
	DeleteUserCheckInLikes(ctx context.Context, userID string) error
	DeleteUserNavigations(ctx context.Context, userID string) error
	DeleteUserImageUploadIntents(ctx context.Context, userID string) error
	DeleteUserProfile(ctx context.Context, userID string) error
	DeleteAuthUser(ctx context.Context, userID string) error
}

type queryRunner interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

type repo struct {
	pool *pgxpool.Pool
	db   queryRunner
	q    *model.Queries
}

// NewRepository constructs a profile Repository backed by a pgxpool and sqlc Queries.
func NewRepository(pool *pgxpool.Pool, q *model.Queries) Repository {
	return &repo{pool: pool, db: pool, q: q}
}

func (r *repo) BeginTx(ctx context.Context) (pgx.Tx, error) {
	tx, err := r.pool.Begin(ctx)
	return dbutil.WrapWithResult(ctx, "dal.profile.BeginTx", tx, err)
}

func (r *repo) WithTx(tx pgx.Tx) Repository {
	return &repo{
		pool: r.pool,
		db:   tx,
		q:    r.q.WithTx(tx),
	}
}

func (r *repo) GetProfile(ctx context.Context, userID string) (*ProfileRow, bool, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil, false, nil
	}
	row, err := r.q.GetProfileByID(ctx, model.GetProfileByIDParams{
		ID:          uID,
		DefaultCity: cities.Default().ID,
	})
	wrapped, found, wrapErr := dbutil.WrapNotFound(ctx, "dal.profile.GetProfile", row, err)
	if wrapErr != nil || !found {
		return nil, found, wrapErr
	}
	out := profileRowFromModel(wrapped)
	return &out, true, nil
}

func (r *repo) GetUserStats(ctx context.Context, userID string) (StatsRow, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return StatsRow{}, nil
	}
	row, err := r.q.GetUserStats(ctx, uID)
	wrapped, wrapErr := dbutil.WrapWithResult(ctx, "dal.profile.GetUserStats", row, err)
	if wrapErr != nil {
		return StatsRow{}, wrapErr
	}
	return StatsRow{
		CafesCount:    int(wrapped.CafesCount),
		CheckinsCount: int(wrapped.CheckinsCount),
	}, nil
}

func (r *repo) UpdateProfile(ctx context.Context, userID string, fields UpdateFields) (*ProfileRow, bool, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil, false, nil
	}
	updates, args := buildProfileUpdates(fields)
	if len(updates) == 0 {
		return r.GetProfile(ctx, userID)
	}

	params := make([]any, 0, len(args)+2)
	params = append(params, uID)
	params = append(params, args...)
	params = append(params, cities.Default().ID)
	defaultCityIdx := len(params)

	sql := fmt.Sprintf(`
		UPDATE profiles
		SET %s, last_seen_at = now()
		WHERE id = $1
		RETURNING
			id, display_name, avatar_url,
			coalesce(current_city, $%d)::text AS current_city,
			current_city_name,
			(last_location IS NOT NULL)::bool AS has_last_location,
			coalesce(ST_Y(last_location::geometry), 0)::float8 AS last_lat,
			coalesce(ST_X(last_location::geometry), 0)::float8 AS last_lng,
			onboarded, created_at,
			show_public_identity, public_handle, identity_consented_at, public_handle_changed_at
	`, strings.Join(updates, ", "), defaultCityIdx)

	var row model.GetProfileByIDRow
	err := r.db.QueryRow(ctx, sql, params...).Scan(
		&row.ID, &row.DisplayName, &row.AvatarUrl, &row.CurrentCity, &row.CurrentCityName,
		&row.HasLastLocation, &row.LastLat, &row.LastLng,
		&row.Onboarded, &row.CreatedAt,
		&row.ShowPublicIdentity, &row.PublicHandle, &row.IdentityConsentedAt, &row.PublicHandleChangedAt,
	)
	wrapped, found, wrapErr := dbutil.WrapNotFound(ctx, "dal.profile.UpdateProfile", row, err)
	if wrapErr != nil || !found {
		return nil, found, wrapErr
	}
	out := profileRowFromModel(wrapped)
	return &out, true, nil
}

func buildProfileUpdates(f UpdateFields) ([]string, []any) {
	var updates []string
	var args []any

	if f.DisplayName != nil {
		args = append(args, *f.DisplayName)
		updates = append(updates, fmt.Sprintf("display_name = $%d", len(args)+1))
	}
	if f.CurrentCity != nil {
		args = append(args, *f.CurrentCity)
		updates = append(updates, fmt.Sprintf("current_city = $%d", len(args)+1))
	}
	if f.Onboarded != nil {
		args = append(args, *f.Onboarded)
		updates = append(updates, fmt.Sprintf("onboarded = $%d", len(args)+1))
	}
	if f.CurrentCityNameSet {
		args = append(args, textFromPtr(f.CurrentCityName))
		updates = append(updates, fmt.Sprintf("current_city_name = $%d", len(args)+1))
	}
	if f.LastLat != nil && f.LastLng != nil {
		args = append(args, *f.LastLng, *f.LastLat)
		lngIdx := len(args)
		latIdx := len(args) + 1
		updates = append(updates, fmt.Sprintf("last_location = ST_SetSRID(ST_MakePoint($%d, $%d), 4326)::geography", lngIdx, latIdx))
	}
	return updates, args
}

func (r *repo) GetProfileIdentity(ctx context.Context, userID string) (*IdentityRow, bool, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil, false, nil
	}
	row, err := r.q.GetProfileIdentity(ctx, uID)
	wrapped, found, wrapErr := dbutil.WrapNotFound(ctx, "dal.profile.GetProfileIdentity", row, err)
	if wrapErr != nil || !found {
		return nil, found, wrapErr
	}
	return &IdentityRow{
		ID:                    uuidString(wrapped.ID),
		DisplayName:           wrapped.DisplayName,
		ShowPublicIdentity:    wrapped.ShowPublicIdentity,
		PublicHandle:          textPtr(wrapped.PublicHandle),
		IdentityConsentedAt:   tsPtr(wrapped.IdentityConsentedAt),
		PublicHandleChangedAt: tsPtr(wrapped.PublicHandleChangedAt),
	}, true, nil
}

func (r *repo) IsPublicHandleTakenByOther(ctx context.Context, handle, userID string) (bool, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return false, nil
	}
	_, err := r.q.IsPublicHandleTakenByOther(ctx, model.IsPublicHandleTakenByOtherParams{
		PublicHandle: handle,
		UserID:       uID,
	})
	_, found, wrapErr := dbutil.WrapNotFound(ctx, "dal.profile.IsPublicHandleTakenByOther", struct{}{}, err)
	return found, wrapErr
}

func (r *repo) IsPublicHandleTaken(ctx context.Context, handle string) (bool, error) {
	_, err := r.q.IsPublicHandleTaken(ctx, handle)
	_, found, wrapErr := dbutil.WrapNotFound(ctx, "dal.profile.IsPublicHandleTaken", struct{}{}, err)
	return found, wrapErr
}

func (r *repo) UpdateProfileIdentity(ctx context.Context, params UpdateIdentityParams) (*IdentityRow, error) {
	uID, ok := parsePgUUID(params.UserID)
	if !ok {
		return nil, errs.New(errs.CodeProfileNotFound, "")
	}
	row, err := r.q.UpdateProfileIdentity(ctx, model.UpdateProfileIdentityParams{
		ID:                    uID,
		ShowPublicIdentity:    params.ShowPublicIdentity,
		PublicHandle:          textFromPtr(params.PublicHandle),
		IdentityConsentedAt:   tsFromPtr(params.IdentityConsentedAt),
		PublicHandleChangedAt: tsFromPtr(params.PublicHandleChangedAt),
	})
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return nil, ErrUniqueViolation
		}
		return nil, dbutil.Wrap(ctx, "dal.profile.UpdateProfileIdentity", err)
	}
	return &IdentityRow{
		ID:                    uuidString(row.ID),
		DisplayName:           row.DisplayName,
		ShowPublicIdentity:    row.ShowPublicIdentity,
		PublicHandle:          textPtr(row.PublicHandle),
		IdentityConsentedAt:   tsPtr(row.IdentityConsentedAt),
		PublicHandleChangedAt: tsPtr(row.PublicHandleChangedAt),
	}, nil
}

func (r *repo) AcquireAccountWriteLock(ctx context.Context, userID string) error {
	return dbutil.Wrap(ctx, "dal.profile.AcquireAccountWriteLock", r.q.AcquireAccountWriteLock(ctx, userID))
}

func (r *repo) LockAccountScope(ctx context.Context, userID string) ([]AccountScopeRow, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil, nil
	}
	rows, err := r.q.LockAccountScope(ctx, uID)
	wrapped, wrapErr := dbutil.WrapWithResult(ctx, "dal.profile.LockAccountScope", rows, err)
	if wrapErr != nil {
		return nil, wrapErr
	}
	out := make([]AccountScopeRow, 0, len(wrapped))
	for _, row := range wrapped {
		var cid *string
		if row.CheckinID.Valid {
			s := uuidString(row.CheckinID)
			cid = &s
		}
		out = append(out, AccountScopeRow{
			CafeID:    uuidString(row.CafeID),
			CheckinID: cid,
		})
	}
	return out, nil
}

func (r *repo) TombstoneUserCheckIns(ctx context.Context, userID string) ([][]byte, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil, nil
	}
	rows, err := r.q.TombstoneUserCheckIns(ctx, uID)
	return dbutil.WrapWithResult(ctx, "dal.profile.TombstoneUserCheckIns", rows, err)
}

func (r *repo) PurgeCafeGalleryBySourceIDs(ctx context.Context, cafeID string, checkinIDs []string) error {
	cID, ok := parsePgUUID(cafeID)
	if !ok || len(checkinIDs) == 0 {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.PurgeCafeGalleryBySourceIDs", r.q.PurgeCafeGalleryBySourceIDs(ctx, model.PurgeCafeGalleryBySourceIDsParams{
		ID:      cID,
		Column2: checkinIDs,
	}))
}

func (r *repo) TransferUserCafesToService(ctx context.Context, userID, serviceAccountID string) (int64, error) {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return 0, nil
	}
	sID, ok := parsePgUUID(serviceAccountID)
	if !ok {
		return 0, nil
	}
	n, err := r.q.TransferUserCafesToService(ctx, model.TransferUserCafesToServiceParams{
		ServiceAccountID: sID,
		UserID:           uID,
	})
	return dbutil.WrapWithResult(ctx, "dal.profile.TransferUserCafesToService", n, err)
}

func (r *repo) DeleteUserCheckInLikes(ctx context.Context, userID string) error {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteUserCheckInLikes", r.q.DeleteUserCheckInLikes(ctx, uID))
}

func (r *repo) DeleteUserNavigations(ctx context.Context, userID string) error {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteUserNavigations", r.q.DeleteUserNavigations(ctx, uID))
}

func (r *repo) DeleteUserImageUploadIntents(ctx context.Context, userID string) error {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteUserImageUploadIntents", r.q.DeleteUserImageUploadIntents(ctx, uID))
}

func (r *repo) DeleteUserProfile(ctx context.Context, userID string) error {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteUserProfile", r.q.DeleteUserProfile(ctx, uID))
}

func (r *repo) DeleteAuthUser(ctx context.Context, userID string) error {
	uID, ok := parsePgUUID(userID)
	if !ok {
		return nil
	}
	return dbutil.Wrap(ctx, "dal.profile.DeleteAuthUser", r.q.DeleteAuthUser(ctx, uID))
}

func profileRowFromModel(r model.GetProfileByIDRow) ProfileRow {
	return ProfileRow{
		ID:                    uuidString(r.ID),
		DisplayName:           r.DisplayName,
		AvatarURL:             textPtr(r.AvatarUrl),
		CurrentCity:           r.CurrentCity,
		CurrentCityName:       textPtr(r.CurrentCityName),
		HasLastLocation:       r.HasLastLocation,
		LastLat:               r.LastLat,
		LastLng:               r.LastLng,
		Onboarded:             r.Onboarded,
		CreatedAt:             r.CreatedAt.Time.UTC(),
		ShowPublicIdentity:    r.ShowPublicIdentity,
		PublicHandle:          textPtr(r.PublicHandle),
		IdentityConsentedAt:   tsPtr(r.IdentityConsentedAt),
		PublicHandleChangedAt: tsPtr(r.PublicHandleChangedAt),
	}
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

func textPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	v := t.String
	return &v
}

func textFromPtr(p *string) pgtype.Text {
	if p == nil {
		return pgtype.Text{}
	}
	return pgtype.Text{String: *p, Valid: true}
}

func tsPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

func tsFromPtr(p *time.Time) pgtype.Timestamptz {
	if p == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: p.UTC(), Valid: true}
}

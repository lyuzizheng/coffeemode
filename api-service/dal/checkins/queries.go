package checkins

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/dal/model"
	"coffeemode-api/util/dbutil"
	"coffeemode-api/util/validation"
)

const (
	mergeGallerySQL = `
UPDATE cafes c
SET gallery = coalesce(c.gallery, '[]'::jsonb) || (
  WITH existing_ids AS (
    SELECT DISTINCT g->>'id' AS id
    FROM jsonb_array_elements(coalesce(c.gallery, '[]'::jsonb)) g
  )
  SELECT coalesce(jsonb_agg(elem), '[]'::jsonb)
  FROM jsonb_array_elements($2::jsonb) elem
  WHERE NOT EXISTS (
    SELECT 1
    FROM existing_ids e
    WHERE e.id = elem->>'id'
  )
)
WHERE c.id = $1`

	toggleLikeSQL = `
WITH checkin AS (
  SELECT id, user_id
  FROM checkins
  WHERE id = $2
    AND deleted_at IS NULL
    AND EXISTS (
      SELECT 1 FROM cafes
      WHERE cafes.id = checkins.cafe_id
        AND cafes.deleted_at IS NULL
        AND (cafes.visibility = 'public' OR cafes.created_by = $1)
    )
  FOR UPDATE
),
deleted AS (
  DELETE FROM checkin_likes
  WHERE user_id = $1
    AND checkin_id = $2
    AND checkin_id IN (SELECT id FROM checkin)
  RETURNING id
),
inserted AS (
  INSERT INTO checkin_likes (user_id, checkin_id)
  SELECT $1, $2
  WHERE NOT EXISTS (SELECT 1 FROM deleted)
    AND EXISTS (SELECT 1 FROM checkin)
    AND (SELECT user_id FROM checkin) <> $1
  RETURNING id
)
SELECT
  (SELECT count(*)::int FROM checkin) AS checkin_count,
  (SELECT count(*)::int FROM inserted) AS inserted_count,
  (SELECT count(*)::int FROM deleted) AS deleted_count,
  coalesce((SELECT user_id FROM checkin) = $1, false) AS is_author`
)

func (r *repo) GetCheckInCafeID(ctx context.Context, checkinID string) (string, bool, error) {
	pgID, ok := dbutil.ParsePgUUID(checkinID)
	if !ok {
		return "", false, ErrInvalidID
	}
	cafeID, err := r.q.GetCheckInCafeID(ctx, pgID)
	res, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.GetCheckInCafeID", cafeID, err)
	if wrapErr != nil || !found {
		return "", false, wrapErr
	}
	return dbutil.UUIDString(res), true, nil
}

func (r *repo) GetCheckInOwner(ctx context.Context, checkinID string) (*CheckInOwnerRow, bool, error) {
	pgID, ok := dbutil.ParsePgUUID(checkinID)
	if !ok {
		return nil, false, ErrInvalidID
	}
	row, err := r.q.GetCheckInOwner(ctx, pgID)
	res, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.GetCheckInOwner", row, err)
	if wrapErr != nil || !found {
		return nil, false, wrapErr
	}
	return &CheckInOwnerRow{
		UserID:    dbutil.UUIDString(res.UserID),
		DeletedAt: dbutil.TimestamptzPtr(res.DeletedAt),
	}, true, nil
}

func (r *repo) LockCafeForUpdate(ctx context.Context, cafeID string) error {
	pgID, ok := dbutil.ParsePgUUID(cafeID)
	if !ok {
		return ErrInvalidID
	}
	_, err := r.q.LockCafeForUpdate(ctx, pgID)
	_, _, wrapErr := dbutil.WrapNotFound(ctx, "checkins.LockCafeForUpdate", true, err)
	return wrapErr
}

func (r *repo) LockCheckInForUpdate(ctx context.Context, checkinID string) (*LockedCheckInRow, bool, error) {
	pgID, ok := dbutil.ParsePgUUID(checkinID)
	if !ok {
		return nil, false, ErrInvalidID
	}
	row, err := r.q.LockCheckInForUpdate(ctx, pgID)
	res, found, wrapErr := dbutil.WrapNotFound(ctx, "checkins.LockCheckInForUpdate", row, err)
	if wrapErr != nil || !found {
		return nil, false, wrapErr
	}
	return &LockedCheckInRow{
		ID:        dbutil.UUIDString(res.ID),
		CafeID:    dbutil.UUIDString(res.CafeID),
		UserID:    dbutil.UUIDString(res.UserID),
		Photos:    res.Photos,
		DeletedAt: dbutil.TimestamptzPtr(res.DeletedAt),
	}, true, nil
}

func (r *repo) RemoveGalleryPhotos(ctx context.Context, cafeID, checkinID string, photoIDs []string) error {
	if len(photoIDs) == 0 {
		return nil
	}
	pgCafeID, okCafe := dbutil.ParsePgUUID(cafeID)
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
	pgID, ok := dbutil.ParsePgUUID(checkinID)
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
	pgCafeID, ok := dbutil.ParsePgUUID(cafeID)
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
	pgID, ok := dbutil.ParsePgUUID(checkinID)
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

func (r *repo) MergeCafeGallery(ctx context.Context, cafeID string, photosJSON []byte) error {
	if r.db == nil {
		return dbutil.Wrap(ctx, "checkins.MergeCafeGallery", ErrPoolNotConfigured)
	}
	pgCafeID, ok := dbutil.ParsePgUUID(cafeID)
	if !ok {
		return ErrInvalidID
	}
	_, err := r.db.Exec(ctx, mergeGallerySQL, pgCafeID, photosJSON)
	return dbutil.Wrap(ctx, "checkins.MergeCafeGallery", err)
}

func (r *repo) UpdateCheckInFields(ctx context.Context, checkinID string, params UpdateCheckInFieldsParams) error {
	if r.db == nil {
		return dbutil.Wrap(ctx, "checkins.UpdateCheckInFields", ErrPoolNotConfigured)
	}
	pgID, ok := dbutil.ParsePgUUID(checkinID)
	if !ok {
		return ErrInvalidID
	}

	sets, args := buildUpdateCheckInSets(params)
	if len(sets) == 0 {
		return nil
	}
	sets = append(sets, "updated_at = now()")
	args = append(args, pgID)
	sqlText := fmt.Sprintf("UPDATE checkins SET %s WHERE id = $%d", strings.Join(sets, ", "), len(args))
	_, err := r.db.Exec(ctx, sqlText, args...)
	return dbutil.Wrap(ctx, "checkins.UpdateCheckInFields", err)
}

func buildUpdateCheckInSets(params UpdateCheckInFieldsParams) ([]string, []any) {
	sets := make([]string, 0, 6)
	args := make([]any, 0, 6)
	add := func(expr string, val any) {
		args = append(args, val)
		sets = append(sets, fmt.Sprintf(expr, len(args)))
	}
	if params.SetScores {
		add("scores = $%d::jsonb", params.ScoresJSON)
	}
	if params.SetMaxStay {
		add("max_stay = $%d", dbutil.TextFromPtr(params.MaxStay))
	}
	if params.SetNote {
		add("note = $%d", dbutil.TextFromPtr(params.Note))
	}
	if params.SetVisitedAt {
		add("visited_at = $%d", pgtype.Timestamptz{Time: params.VisitedAt.UTC(), Valid: true})
	}
	if params.SetPhotos {
		add("photos = $%d::jsonb", params.PhotosJSON)
	}
	return sets, args
}

func (r *repo) ToggleCheckInLike(ctx context.Context, userID, checkinID string) (*ToggleLikeRow, error) {
	if r.db == nil {
		return nil, dbutil.Wrap(ctx, "checkins.ToggleCheckInLike", ErrPoolNotConfigured)
	}
	pgUserID, okUser := dbutil.ParsePgUUID(userID)
	pgCheckinID, okCheckin := dbutil.ParsePgUUID(checkinID)
	if !okUser || !okCheckin {
		return nil, ErrInvalidID
	}

	var out ToggleLikeRow
	err := r.db.QueryRow(ctx, toggleLikeSQL, pgUserID, pgCheckinID).Scan(
		&out.CheckinCount,
		&out.InsertedCount,
		&out.DeletedCount,
		&out.IsAuthor,
	)
	if err != nil {
		if isSelfLikeTriggerError(err) {
			return nil, ErrSelfLike
		}
		return nil, dbutil.Wrap(ctx, "checkins.ToggleCheckInLike", err)
	}
	return &out, nil
}

func isSelfLikeTriggerError(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return strings.Contains(strings.ToLower(pgErr.Message), "self-likes are not allowed")
}

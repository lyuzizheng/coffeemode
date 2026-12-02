package checkins

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/util/dbutil"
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

	newestFeedSQL = `
SELECT c.id, c.scores, c.max_stay, c.note, c.photos, c.likes_count, c.visited_at,
       (cl.user_id IS NOT NULL) AS liked_by_viewer,
       coalesce(c.user_id = $2, false) AS owned_by_viewer,
       to_char(c.visited_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS cursor_visited_at,
       CASE WHEN p.show_public_identity THEN p.public_handle END AS author_handle,
       CASE WHEN p.show_public_identity THEN p.display_name END AS author_display_name,
       CASE WHEN p.show_public_identity THEN p.avatar_url END AS author_avatar_url
FROM checkins c
LEFT JOIN checkin_likes cl
  ON cl.checkin_id = c.id AND cl.user_id = $2
LEFT JOIN profiles p ON p.id = c.user_id
WHERE c.cafe_id = $1
  AND c.deleted_at IS NULL
  AND ($3::timestamptz IS NULL OR (c.visited_at, c.id) < ($3::timestamptz, $4::uuid))
ORDER BY c.visited_at DESC, c.id DESC
LIMIT $5`

	helpfulLiveFeedSQL = `
SELECT c.id, c.scores, c.max_stay, c.note, c.photos, c.likes_count, c.visited_at,
       (cl.user_id IS NOT NULL) AS liked_by_viewer,
       coalesce(c.user_id = $2, false) AS owned_by_viewer,
       to_char(c.visited_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS cursor_visited_at,
       CASE WHEN p.show_public_identity THEN p.public_handle END AS author_handle,
       CASE WHEN p.show_public_identity THEN p.display_name END AS author_display_name,
       CASE WHEN p.show_public_identity THEN p.avatar_url END AS author_avatar_url
FROM checkins c
LEFT JOIN checkin_likes cl
  ON cl.checkin_id = c.id AND cl.user_id = $2
LEFT JOIN profiles p ON p.id = c.user_id
WHERE c.cafe_id = $1
  AND c.deleted_at IS NULL
  AND (
    $3::int IS NULL
    OR (c.likes_count, c.visited_at, c.id) < ($3::int, $4::timestamptz, $5::uuid)
  )
ORDER BY c.likes_count DESC, c.visited_at DESC, c.id DESC
LIMIT $6`

	helpfulSnapshotFeedSQL = `
WITH active_run AS (
  SELECT id FROM helpful_ranking_runs WHERE status = 'active' LIMIT 1
)
SELECT r.id AS run_id,
       page.id, page.scores, page.max_stay, page.note, page.photos,
       page.likes_count, page.visited_at, page.snapshot_score,
       page.liked_by_viewer, page.owned_by_viewer, page.cursor_visited_at,
       page.author_handle, page.author_display_name, page.author_avatar_url
FROM active_run r
LEFT JOIN LATERAL (
  SELECT c.id, c.scores, c.max_stay, c.note, c.photos, e.likes_count, c.visited_at,
         e.score AS snapshot_score,
         (cl.user_id IS NOT NULL) AS liked_by_viewer,
         coalesce(c.user_id = $1, false) AS owned_by_viewer,
         to_char(e.visited_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS cursor_visited_at,
         CASE WHEN p.show_public_identity THEN p.public_handle END AS author_handle,
         CASE WHEN p.show_public_identity THEN p.display_name END AS author_display_name,
         CASE WHEN p.show_public_identity THEN p.avatar_url END AS author_avatar_url
  FROM helpful_ranking_entries e
  JOIN checkins c ON c.id = e.checkin_id
  LEFT JOIN checkin_likes cl
    ON cl.checkin_id = c.id AND cl.user_id = $1
  LEFT JOIN profiles p ON p.id = c.user_id
  WHERE e.run_id = r.id
    AND e.cafe_id = $2
    AND c.deleted_at IS NULL
    AND (
      $3::double precision IS NULL
      OR (e.score, e.visited_at, e.checkin_id) < ($3::double precision, $4::timestamptz, $5::uuid)
    )
  ORDER BY e.score DESC, e.visited_at DESC, e.checkin_id DESC
  LIMIT $6
) page ON true
ORDER BY page.snapshot_score DESC, page.cursor_visited_at DESC, page.id DESC`
)

func (r *repo) MergeCafeGallery(ctx context.Context, cafeID string, photosJSON []byte) error {
	if r.db == nil {
		return dbutil.Wrap(ctx, "checkins.MergeCafeGallery", ErrPoolNotConfigured)
	}
	pgCafeID, ok := parsePgUUID(cafeID)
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
	pgID, ok := parsePgUUID(checkinID)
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
		add("max_stay = $%d", textFromPtr(params.MaxStay))
	}
	if params.SetNote {
		add("note = $%d", textFromPtr(params.Note))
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
	pgUserID, okUser := parsePgUUID(userID)
	pgCheckinID, okCheckin := parsePgUUID(checkinID)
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

func (r *repo) QueryNewestFeedPage(
	ctx context.Context,
	cafeID, viewerID string,
	cursor *FeedCursor,
	pageSize int,
) ([]FeedRow, error) {
	if r.db == nil {
		return nil, dbutil.Wrap(ctx, "checkins.QueryNewestFeedPage", ErrPoolNotConfigured)
	}
	pgCafeID, ok := parsePgUUID(cafeID)
	if !ok {
		return []FeedRow{}, nil
	}
	pgViewerID, _ := parsePgUUIDOptional(viewerID)
	pgCursorTS, pgCursorID := cursorTimeAndID(cursor)

	rows, err := r.db.Query(ctx, newestFeedSQL, pgCafeID, pgViewerID, pgCursorTS, pgCursorID, pageSize+1)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "checkins.QueryNewestFeedPage", err)
	}
	defer rows.Close()
	return scanLiveFeedRows(ctx, "checkins.QueryNewestFeedPage", rows)
}

func (r *repo) QueryHelpfulFeedPage(
	ctx context.Context,
	cafeID, viewerID string,
	cursor *FeedCursor,
	pageSize int,
) (*HelpfulFeedResult, error) {
	if r.db == nil {
		return nil, dbutil.Wrap(ctx, "checkins.QueryHelpfulFeedPage", ErrPoolNotConfigured)
	}
	pgCafeID, ok := parsePgUUID(cafeID)
	if !ok {
		return &HelpfulFeedResult{Rows: []FeedRow{}}, nil
	}
	pgViewerID, _ := parsePgUUIDOptional(viewerID)
	pgCursorTS, pgCursorID := cursorTimeAndID(cursor)

	var pgScore pgtype.Float8
	if cursor != nil && cursor.Version == 2 {
		pgScore = pgtype.Float8{Float64: cursor.Score, Valid: true}
	}

	snapRows, err := r.db.Query(
		ctx, helpfulSnapshotFeedSQL, pgViewerID, pgCafeID, pgScore, pgCursorTS, pgCursorID, pageSize+1,
	)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "checkins.QueryHelpfulFeedPage.snapshot", err)
	}
	defer snapRows.Close()

	runID, hasActiveRun, feedRows, err := scanSnapshotFeedRows(ctx, snapRows)
	if err != nil {
		return nil, err
	}
	if !hasActiveRun {
		return r.queryHelpfulLiveFallback(ctx, pgCafeID, pgViewerID, cursor, pageSize)
	}
	if cursor != nil && (cursor.Version == 1 || cursor.Run != runID) {
		return nil, ErrCursorVersionExpired
	}
	return &HelpfulFeedResult{Rows: feedRows, RunID: runID}, nil
}

func (r *repo) queryHelpfulLiveFallback(
	ctx context.Context,
	pgCafeID, pgViewerID pgtype.UUID,
	cursor *FeedCursor,
	pageSize int,
) (*HelpfulFeedResult, error) {
	if cursor != nil && cursor.Version == 2 {
		return nil, ErrCursorVersionExpired
	}
	pgCursorTS, pgCursorID := cursorTimeAndID(cursor)
	var pgLikes pgtype.Int4
	if cursor != nil && cursor.Version == 1 && cursor.Likes != nil {
		pgLikes = pgtype.Int4{Int32: clampNonNegInt32(*cursor.Likes), Valid: true}
	}

	rows, err := r.db.Query(ctx, helpfulLiveFeedSQL, pgCafeID, pgViewerID, pgLikes, pgCursorTS, pgCursorID, pageSize+1)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "checkins.QueryHelpfulFeedPage.live", err)
	}
	defer rows.Close()
	feedRows, err := scanLiveFeedRows(ctx, "checkins.QueryHelpfulFeedPage.live", rows)
	if err != nil {
		return nil, err
	}
	return &HelpfulFeedResult{Rows: feedRows}, nil
}

func scanLiveFeedRows(ctx context.Context, op string, rows pgx.Rows) ([]FeedRow, error) {
	out := make([]FeedRow, 0)
	for rows.Next() {
		var (
			id                                       pgtype.UUID
			scores, photos                           []byte
			maxStay, note                            pgtype.Text
			likesCount                               int32
			visitedAt                                pgtype.Timestamptz
			likedByViewer, ownedByViewer             bool
			cursorVisitedAt                          string
			authorHandle, authorDisplay, authorAvURL pgtype.Text
		)
		if err := rows.Scan(
			&id, &scores, &maxStay, &note, &photos, &likesCount, &visitedAt,
			&likedByViewer, &ownedByViewer, &cursorVisitedAt,
			&authorHandle, &authorDisplay, &authorAvURL,
		); err != nil {
			return nil, dbutil.Wrap(ctx, op, err)
		}
		out = append(out, FeedRow{
			ID:                uuidString(id),
			Scores:            scores,
			MaxStay:           textPtr(maxStay),
			Note:              textPtr(note),
			Photos:            photos,
			LikesCount:        int(likesCount),
			VisitedAt:         visitedAt.Time.UTC(),
			LikedByViewer:     likedByViewer,
			OwnedByViewer:     ownedByViewer,
			CursorVisitedAt:   cursorVisitedAt,
			AuthorHandle:      textPtr(authorHandle),
			AuthorDisplayName: textPtr(authorDisplay),
			AuthorAvatarURL:   textPtr(authorAvURL),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, dbutil.Wrap(ctx, op, err)
	}
	return out, nil
}

func scanSnapshotFeedRows(ctx context.Context, rows pgx.Rows) (runID string, hasActiveRun bool, out []FeedRow, err error) {
	out = make([]FeedRow, 0)
	for rows.Next() {
		var (
			pgRunID, id                              pgtype.UUID
			scores, photos                           []byte
			maxStay, note, cursorVisitedAt           pgtype.Text
			likesCount                               pgtype.Int4
			visitedAt                                pgtype.Timestamptz
			snapshotScore                            pgtype.Float8
			likedByViewer, ownedByViewer             pgtype.Bool
			authorHandle, authorDisplay, authorAvURL pgtype.Text
		)
		if scanErr := rows.Scan(
			&pgRunID,
			&id, &scores, &maxStay, &note, &photos, &likesCount, &visitedAt, &snapshotScore,
			&likedByViewer, &ownedByViewer, &cursorVisitedAt,
			&authorHandle, &authorDisplay, &authorAvURL,
		); scanErr != nil {
			return "", false, nil, dbutil.Wrap(ctx, "checkins.QueryHelpfulFeedPage.snapshot", scanErr)
		}
		if !hasActiveRun && pgRunID.Valid {
			runID = uuidString(pgRunID)
			hasActiveRun = true
		}
		if !id.Valid {
			// Sentinel row from LEFT JOIN LATERAL on an empty page.
			continue
		}
		var scorePtr *float64
		if snapshotScore.Valid {
			v := snapshotScore.Float64
			scorePtr = &v
		}
		out = append(out, FeedRow{
			ID:                uuidString(id),
			Scores:            scores,
			MaxStay:           textPtr(maxStay),
			Note:              textPtr(note),
			Photos:            photos,
			LikesCount:        int(likesCount.Int32),
			SnapshotScore:     scorePtr,
			VisitedAt:         visitedAt.Time.UTC(),
			LikedByViewer:     likedByViewer.Valid && likedByViewer.Bool,
			OwnedByViewer:     ownedByViewer.Valid && ownedByViewer.Bool,
			CursorVisitedAt:   cursorVisitedAt.String,
			AuthorHandle:      textPtr(authorHandle),
			AuthorDisplayName: textPtr(authorDisplay),
			AuthorAvatarURL:   textPtr(authorAvURL),
		})
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return "", false, nil, dbutil.Wrap(ctx, "checkins.QueryHelpfulFeedPage.snapshot", rowsErr)
	}
	return runID, hasActiveRun, out, nil
}

func cursorTimeAndID(cursor *FeedCursor) (pgtype.Timestamptz, pgtype.UUID) {
	if cursor == nil {
		return pgtype.Timestamptz{}, pgtype.UUID{}
	}
	pgID, _ := parsePgUUID(cursor.ID)
	return pgtype.Timestamptz{Time: cursor.VisitedAt.UTC(), Valid: true}, pgID
}

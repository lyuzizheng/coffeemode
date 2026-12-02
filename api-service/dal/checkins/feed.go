package checkins

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/util/dbutil"
)

const (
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

func (r *repo) QueryNewestFeedPage(
	ctx context.Context,
	cafeID, viewerID string,
	cursor *FeedCursor,
	pageSize int,
) ([]FeedRow, error) {
	if r.db == nil {
		return nil, dbutil.Wrap(ctx, "checkins.QueryNewestFeedPage", ErrPoolNotConfigured)
	}
	pgCafeID, ok := dbutil.ParsePgUUID(cafeID)
	if !ok {
		return []FeedRow{}, nil
	}
	pgViewerID, _ := dbutil.ParsePgUUIDOptional(viewerID)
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
	pgCafeID, ok := dbutil.ParsePgUUID(cafeID)
	if !ok {
		return &HelpfulFeedResult{Rows: []FeedRow{}}, nil
	}
	pgViewerID, _ := dbutil.ParsePgUUIDOptional(viewerID)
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
			ID:                dbutil.UUIDString(id),
			Scores:            scores,
			MaxStay:           dbutil.TextPtr(maxStay),
			Note:              dbutil.TextPtr(note),
			Photos:            photos,
			LikesCount:        int(likesCount),
			VisitedAt:         visitedAt.Time.UTC(),
			LikedByViewer:     likedByViewer,
			OwnedByViewer:     ownedByViewer,
			CursorVisitedAt:   cursorVisitedAt,
			AuthorHandle:      dbutil.TextPtr(authorHandle),
			AuthorDisplayName: dbutil.TextPtr(authorDisplay),
			AuthorAvatarURL:   dbutil.TextPtr(authorAvURL),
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
			runID = dbutil.UUIDString(pgRunID)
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
			ID:                dbutil.UUIDString(id),
			Scores:            scores,
			MaxStay:           dbutil.TextPtr(maxStay),
			Note:              dbutil.TextPtr(note),
			Photos:            photos,
			LikesCount:        int(likesCount.Int32),
			SnapshotScore:     scorePtr,
			VisitedAt:         visitedAt.Time.UTC(),
			LikedByViewer:     likedByViewer.Valid && likedByViewer.Bool,
			OwnedByViewer:     ownedByViewer.Valid && ownedByViewer.Bool,
			CursorVisitedAt:   cursorVisitedAt.String,
			AuthorHandle:      dbutil.TextPtr(authorHandle),
			AuthorDisplayName: dbutil.TextPtr(authorDisplay),
			AuthorAvatarURL:   dbutil.TextPtr(authorAvURL),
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
	pgID, _ := dbutil.ParsePgUUID(cursor.ID)
	return pgtype.Timestamptz{Time: cursor.VisitedAt.UTC(), Valid: true}, pgID
}

package profile

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/util/dbutil"
)

// ListUserCafes returns up to limit+1 distinct visited cafes ordered by latest visited_at DESC, id DESC.
func (r *repo) ListUserCafes(
	ctx context.Context,
	userID, viewerID string,
	limit int,
	cursor *Cursor,
) ([]UserCafeRow, error) {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return nil, nil
	}

	params := []any{uID, limit + 1}
	visibilityClause := "AND c.visibility = 'public'"
	if vID, vOK := dbutil.ParsePgUUID(viewerID); vOK {
		params = append(params, vID)
		visibilityClause = fmt.Sprintf("AND (c.visibility = 'public' OR c.created_by = $%d)", len(params))
	}

	cursorClause := ""
	if cursor != nil {
		params = append(params, cursor.VisitedAt, cursor.ID)
		cursorClause = fmt.Sprintf(
			"HAVING (max(ch.visited_at), c.id) < ($%d::timestamptz, $%d::uuid)",
			len(params)-1,
			len(params),
		)
	}

	sql := fmt.Sprintf(`
		SELECT
			c.id,
			c.name,
			coalesce(c.city, '')::text AS city,
			(c.gallery->0->>'card')::text AS cover,
			max(ch.visited_at) AS last_visited_at,
			to_char(max(ch.visited_at) AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS cursor_visited_at,
			count(ch.id)::bigint AS checkins_count,
			bool_or(c.created_by = $1 OR ch.is_creation = true) AS is_creation,
			c.visibility
		FROM checkins ch
		JOIN cafes c ON c.id = ch.cafe_id AND c.deleted_at IS NULL
		WHERE ch.user_id = $1
			AND ch.deleted_at IS NULL
			%s
		GROUP BY c.id, c.name, c.city, c.gallery->0->>'card', c.visibility
		%s
		ORDER BY last_visited_at DESC, c.id DESC
		LIMIT $2
	`, visibilityClause, cursorClause)

	rows, err := r.db.Query(ctx, sql, params...)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "dal.profile.ListUserCafes", err)
	}
	defer rows.Close()

	return scanUserCafeRows(ctx, rows)
}

func scanUserCafeRows(ctx context.Context, rows pgx.Rows) ([]UserCafeRow, error) {
	var out []UserCafeRow
	for rows.Next() {
		var (
			id              pgtype.UUID
			name            string
			city            string
			cover           pgtype.Text
			lastVisitedAt   pgtype.Timestamptz
			cursorVisitedAt string
			checkinsCount   int64
			isCreation      bool
			visibility      string
		)
		if scanErr := rows.Scan(
			&id, &name, &city, &cover, &lastVisitedAt, &cursorVisitedAt,
			&checkinsCount, &isCreation, &visibility,
		); scanErr != nil {
			return nil, dbutil.Wrap(ctx, "dal.profile.ListUserCafes.Scan", scanErr)
		}
		out = append(out, UserCafeRow{
			ID:              dbutil.UUIDString(id),
			Name:            name,
			City:            city,
			Cover:           dbutil.TextPtr(cover),
			LastVisitedAt:   lastVisitedAt.Time.UTC(),
			CursorVisitedAt: cursorVisitedAt,
			CheckinsCount:   int(checkinsCount),
			IsCreation:      isCreation,
			Visibility:      visibility,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, dbutil.Wrap(ctx, "dal.profile.ListUserCafes.Rows", err)
	}
	return out, nil
}

// ListUserCheckIns returns up to limit+1 live check-ins ordered by visited_at DESC, id DESC.
func (r *repo) ListUserCheckIns(
	ctx context.Context,
	userID string,
	limit int,
	cursor *Cursor,
) ([]UserCheckInRow, error) {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return nil, nil
	}

	params := []any{uID, limit + 1}
	cursorClause := ""
	if cursor != nil {
		params = append(params, cursor.VisitedAt, cursor.ID)
		cursorClause = fmt.Sprintf(
			"AND (ch.visited_at, ch.id) < ($%d::timestamptz, $%d::uuid)",
			len(params)-1,
			len(params),
		)
	}

	sql := fmt.Sprintf(`
		SELECT
			ch.id,
			ch.cafe_id,
			coalesce(c.name, '')::text AS cafe_name,
			coalesce(c.city, '')::text AS cafe_city,
			(c.id IS NULL OR c.deleted_at IS NOT NULL)::bool AS cafe_is_deleted,
			ch.visited_at,
			to_char(ch.visited_at AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS.US"Z"') AS cursor_visited_at,
			ch.scores,
			ch.max_stay,
			ch.likes_count,
			ch.note,
			ch.photos,
			ch.is_creation
		FROM checkins ch
		LEFT JOIN cafes c ON c.id = ch.cafe_id
		WHERE ch.user_id = $1
			AND ch.deleted_at IS NULL
			%s
		ORDER BY ch.visited_at DESC, ch.id DESC
		LIMIT $2
	`, cursorClause)

	rows, err := r.db.Query(ctx, sql, params...)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "dal.profile.ListUserCheckIns", err)
	}
	defer rows.Close()

	return scanUserCheckInRows(ctx, rows)
}

func scanUserCheckInRows(ctx context.Context, rows pgx.Rows) ([]UserCheckInRow, error) {
	var out []UserCheckInRow
	for rows.Next() {
		var (
			id              pgtype.UUID
			cafeID          pgtype.UUID
			cafeName        string
			cafeCity        string
			cafeIsDeleted   bool
			visitedAt       pgtype.Timestamptz
			cursorVisitedAt string
			scoresJSON      []byte
			maxStay         pgtype.Text
			likesCount      int32
			note            pgtype.Text
			photosJSON      []byte
			isCreation      bool
		)
		if scanErr := rows.Scan(
			&id, &cafeID, &cafeName, &cafeCity, &cafeIsDeleted,
			&visitedAt, &cursorVisitedAt, &scoresJSON, &maxStay,
			&likesCount, &note, &photosJSON, &isCreation,
		); scanErr != nil {
			return nil, dbutil.Wrap(ctx, "dal.profile.ListUserCheckIns.Scan", scanErr)
		}
		out = append(out, UserCheckInRow{
			ID:              dbutil.UUIDString(id),
			CafeID:          dbutil.UUIDString(cafeID),
			CafeName:        cafeName,
			CafeCity:        cafeCity,
			CafeIsDeleted:   cafeIsDeleted,
			VisitedAt:       visitedAt.Time.UTC(),
			CursorVisitedAt: cursorVisitedAt,
			ScoresJSON:      scoresJSON,
			MaxStay:         dbutil.TextPtr(maxStay),
			LikesCount:      int(likesCount),
			Note:            dbutil.TextPtr(note),
			PhotosJSON:      photosJSON,
			IsCreation:      isCreation,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, dbutil.Wrap(ctx, "dal.profile.ListUserCheckIns.Rows", err)
	}
	return out, nil
}

// GetExportData fetches all user-owned rows for the GDPR export bundle.
func (r *repo) GetExportData(ctx context.Context, userID string) (*ExportData, error) {
	uID, ok := dbutil.ParsePgUUID(userID)
	if !ok {
		return &ExportData{}, nil
	}
	prof, _, err := r.GetProfile(ctx, userID)
	if err != nil {
		return nil, err
	}
	checkins, err := r.q.ListExportCheckIns(ctx, uID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "dal.profile.ListExportCheckIns", err)
	}
	cafes, err := r.q.ListExportCafesCreated(ctx, uID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "dal.profile.ListExportCafesCreated", err)
	}
	navs, err := r.q.ListExportNavigations(ctx, uID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "dal.profile.ListExportNavigations", err)
	}
	likes, err := r.q.ListExportCheckInLikes(ctx, uID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "dal.profile.ListExportCheckInLikes", err)
	}
	intents, err := r.q.ListExportImageUploadIntents(ctx, uID)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "dal.profile.ListExportImageUploadIntents", err)
	}
	return &ExportData{
		Profile:       prof,
		CheckIns:      checkins,
		CafesCreated:  cafes,
		Navigations:   navs,
		CheckInLikes:  likes,
		UploadIntents: intents,
	}, nil
}

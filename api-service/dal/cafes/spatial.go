package cafes

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	"coffeemode-api/util/dbutil"
)

const (
	listNearbyPublicSQL = `
SELECT id, name,
       ST_Y(location::geometry) AS lat,
       ST_X(location::geometry) AS lng,
       address, city, tz, opening_hours, price_range, work_stats,
       gallery->0->>'card' AS cover,
       created_by, visibility,
       (location <-> ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography) AS distance_m
FROM cafes
WHERE deleted_at IS NULL
  AND visibility = 'public'
  AND ST_DWithin(location, ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography, $3::float8 * 1000)
ORDER BY distance_m ASC
LIMIT $4`

	listNearbyViewerSQL = `
SELECT id, name,
       ST_Y(location::geometry) AS lat,
       ST_X(location::geometry) AS lng,
       address, city, tz, opening_hours, price_range, work_stats,
       gallery->0->>'card' AS cover,
       created_by, visibility,
       (location <-> ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography) AS distance_m
FROM cafes
WHERE deleted_at IS NULL
  AND (visibility = 'public' OR created_by = $5)
  AND ST_DWithin(location, ST_SetSRID(ST_MakePoint($2, $1), 4326)::geography, $3::float8 * 1000)
ORDER BY distance_m ASC
LIMIT $4`

	getCafeByIDSQL = `
SELECT c.id, c.name,
       ST_Y(c.location::geometry) AS lat,
       ST_X(c.location::geometry) AS lng,
       c.address, c.city, c.description, c.gallery, c.opening_hours, c.tz,
       c.gallery->0->>'card' AS cover,
       c.price_range, c.google_place_id, c.apple_poi_id, c.work_stats,
       coalesce(to_jsonb(c) ->> 'source', 'user_confirmed') AS source,
       c.created_by, c.visibility,
       c.created_at, c.updated_at,
       CASE WHEN p.show_public_identity THEN p.public_handle END AS author_handle,
       CASE WHEN p.show_public_identity THEN p.display_name END AS author_display_name,
       CASE WHEN p.show_public_identity THEN p.avatar_url END AS author_avatar_url
FROM cafes c
LEFT JOIN profiles p ON p.id = c.created_by
WHERE c.id = $1 AND c.deleted_at IS NULL`

	getLocationPublicSQL = `
SELECT ST_Y(location::geometry) AS lat, ST_X(location::geometry) AS lng
FROM cafes
WHERE id = $1 AND visibility = 'public'`

	getLocationViewerSQL = `
SELECT ST_Y(location::geometry) AS lat, ST_X(location::geometry) AS lng
FROM cafes
WHERE id = $1 AND (visibility = 'public' OR created_by = $2)`

	insertCafeSQL = `
INSERT INTO cafes (name, location, address, city, tz, opening_hours, price_range,
                   google_place_id, apple_poi_id, created_by)
VALUES ($1, ST_SetSRID(ST_MakePoint($3, $2), 4326)::geography, $4, $5, $6, $7::jsonb, $8, $9, $10, $11)
RETURNING id`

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
)

func (r *repo) ListCafesNearby(ctx context.Context, params NearbyCafesParams) ([]NearbyCafeRow, error) {
	if r.db == nil {
		return nil, dbutil.Wrap(ctx, "cafes.ListCafesNearby", ErrPoolNotConfigured)
	}
	sqlText := listNearbyPublicSQL
	args := []any{params.Lat, params.Lng, params.RadiusKm, params.Limit}
	if vid, hasViewer := parsePgUUIDOptional(params.ViewerID); hasViewer {
		sqlText = listNearbyViewerSQL
		args = append(args, vid)
	}

	rows, err := r.db.Query(ctx, sqlText, args...)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "cafes.ListCafesNearby", err)
	}
	defer rows.Close()

	var out []NearbyCafeRow
	for rows.Next() {
		var (
			id, createdBy            pgtype.UUID
			address, city, tz, cover pgtype.Text
			priceRange               pgtype.Int2
			openingHours, workStats  []byte
			name, visibility         string
			lat, lng, distanceM      float64
		)
		if scanErr := rows.Scan(
			&id, &name, &lat, &lng,
			&address, &city, &tz, &openingHours, &priceRange, &workStats,
			&cover, &createdBy, &visibility, &distanceM,
		); scanErr != nil {
			return nil, dbutil.Wrap(ctx, "cafes.ListCafesNearby.scan", scanErr)
		}
		out = append(out, NearbyCafeRow{
			ID:           pgUUIDToString(id),
			Name:         name,
			Lat:          lat,
			Lng:          lng,
			Address:      pgTextToPtr(address),
			City:         pgTextToPtr(city),
			TZ:           pgTextToPtr(tz),
			OpeningHours: openingHours,
			PriceRange:   pgInt2ToPtr(priceRange),
			WorkStats:    workStats,
			Cover:        pgTextToPtr(cover),
			CreatedBy:    pgUUIDToPtr(createdBy),
			Visibility:   visibility,
			DistanceM:    distanceM,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, dbutil.Wrap(ctx, "cafes.ListCafesNearby.rows", err)
	}
	return out, nil
}

func (r *repo) GetCafe(ctx context.Context, id string) (*CafeDetailRow, bool, error) {
	if r.db == nil {
		return nil, false, dbutil.Wrap(ctx, "cafes.GetCafe", ErrPoolNotConfigured)
	}
	cid, ok := parsePgUUIDOptional(id)
	if !ok {
		return nil, false, nil
	}

	var (
		rowID, createdBy                                 pgtype.UUID
		address, city, desc, tz, cover                   pgtype.Text
		googlePlaceID, applePOIID                        pgtype.Text
		authorHandle, authorDisplayName, authorAvatarURL pgtype.Text
		priceRange                                       pgtype.Int2
		createdAt, updatedAt                             pgtype.Timestamptz
		gallery, openingHours, workStats                 []byte
		name, source, visibility                         string
		lat, lng                                         float64
	)
	err := r.db.QueryRow(ctx, getCafeByIDSQL, cid).Scan(
		&rowID, &name, &lat, &lng,
		&address, &city, &desc, &gallery, &openingHours, &tz,
		&cover, &priceRange, &googlePlaceID, &applePOIID, &workStats,
		&source, &createdBy, &visibility,
		&createdAt, &updatedAt,
		&authorHandle, &authorDisplayName, &authorAvatarURL,
	)
	if err != nil {
		_, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.GetCafe", struct{}{}, err)
		return nil, found, wrapErr
	}
	return &CafeDetailRow{
		ID:                pgUUIDToString(rowID),
		Name:              name,
		Lat:               lat,
		Lng:               lng,
		Address:           pgTextToPtr(address),
		City:              pgTextToPtr(city),
		Description:       pgTextToPtr(desc),
		Gallery:           gallery,
		OpeningHours:      openingHours,
		TZ:                pgTextToPtr(tz),
		Cover:             pgTextToPtr(cover),
		PriceRange:        pgInt2ToPtr(priceRange),
		GooglePlaceID:     pgTextToPtr(googlePlaceID),
		ApplePOIID:        pgTextToPtr(applePOIID),
		WorkStats:         workStats,
		Source:            source,
		CreatedBy:         pgUUIDToPtr(createdBy),
		Visibility:        visibility,
		CreatedAt:         createdAt.Time.UTC(),
		UpdatedAt:         updatedAt.Time.UTC(),
		AuthorHandle:      pgTextToPtr(authorHandle),
		AuthorDisplayName: pgTextToPtr(authorDisplayName),
		AuthorAvatarURL:   pgTextToPtr(authorAvatarURL),
	}, true, nil
}

func (r *repo) GetCafeLocation(ctx context.Context, id, viewerID string) (*CafeLocation, bool, error) {
	if r.db == nil {
		return nil, false, dbutil.Wrap(ctx, "cafes.GetCafeLocation", ErrPoolNotConfigured)
	}
	cid, ok := parsePgUUIDOptional(id)
	if !ok {
		return nil, false, nil
	}

	sqlText := getLocationPublicSQL
	args := []any{cid}
	if vid, hasViewer := parsePgUUIDOptional(viewerID); hasViewer {
		sqlText = getLocationViewerSQL
		args = append(args, vid)
	}

	var lat, lng float64
	err := r.db.QueryRow(ctx, sqlText, args...).Scan(&lat, &lng)
	if err != nil {
		_, found, wrapErr := dbutil.WrapNotFound(ctx, "cafes.GetCafeLocation", struct{}{}, err)
		return nil, found, wrapErr
	}
	return &CafeLocation{Lat: lat, Lng: lng}, true, nil
}

func (r *repo) InsertCafe(ctx context.Context, params InsertCafeParams) (string, error) {
	if r.db == nil {
		return "", dbutil.Wrap(ctx, "cafes.InsertCafe", ErrPoolNotConfigured)
	}
	uid, err := parsePgUUID(params.CreatedBy)
	if err != nil {
		return "", dbutil.Wrap(ctx, "cafes.InsertCafe", ErrInvalidID)
	}
	var openingHours any
	if len(params.OpeningHours) > 0 {
		openingHours = string(params.OpeningHours)
	}
	var priceRange pgtype.Int2
	if params.PriceRange != nil {
		priceRange = pgtype.Int2{Int16: int16(*params.PriceRange), Valid: true} //nolint:gosec // validated 1..4
	}

	var id pgtype.UUID
	err = r.db.QueryRow(ctx, insertCafeSQL,
		params.Name,
		params.Lat,
		params.Lng,
		toPgText(params.Address),
		toPgText(params.City),
		params.TZ,
		openingHours,
		priceRange,
		toPgText(params.GooglePlaceID),
		toPgText(params.ApplePOIID),
		uid,
	).Scan(&id)
	if err != nil {
		if isUniqueViolation(err) {
			return "", ErrUniqueViolation
		}
		return "", dbutil.Wrap(ctx, "cafes.InsertCafe", err)
	}
	return pgUUIDToString(id), nil
}

func (r *repo) MergeCafeGallery(ctx context.Context, cafeID string, photosJSON []byte) error {
	if r.db == nil {
		return dbutil.Wrap(ctx, "cafes.MergeCafeGallery", ErrPoolNotConfigured)
	}
	cid, err := parsePgUUID(cafeID)
	if err != nil {
		return dbutil.Wrap(ctx, "cafes.MergeCafeGallery", ErrInvalidID)
	}
	_, err = r.db.Exec(ctx, mergeGallerySQL, cid, string(photosJSON))
	return dbutil.Wrap(ctx, "cafes.MergeCafeGallery", err)
}

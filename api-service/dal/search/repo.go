// Package search provides Postgres persistence for unified cafe search and cache versioning.
package search

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"coffeemode-api/dal/model"
	"coffeemode-api/util/dbutil"
)

// CafeSearchParams holds the SQL pushdown filters for SearchCafesInDB.
type CafeSearchParams struct {
	Q               string
	City            string
	ViewerID        string
	FilterWifi      *int
	FilterOutlets   *int
	FilterSeats     *int
	FilterTemp      *int
	FilterCoffee    *int
	FilterOverall   *int
	AllowedMaxStays []string
	OpenNow         bool
	Instant         time.Time
	Limit           int
	Offset          int
}

// CafeSearchRow is one cafe row returned by SearchCafesInDB.
type CafeSearchRow struct {
	ID            string
	Name          string
	Lat           float64
	Lng           float64
	Address       *string
	City          *string
	TZ            *string
	OpeningHours  []byte
	PriceRange    *int
	GooglePlaceID *string
	ApplePOIID    *string
	CreatedBy     *string
	Visibility    string
	WorkStats     []byte
	Cover         *string
}

// Repository defines Postgres operations for the search domain.
type Repository interface {
	SearchCafesInDB(ctx context.Context, params CafeSearchParams) ([]CafeSearchRow, error)
	CafesDataVersion(ctx context.Context) (string, error)
}

type repo struct {
	pool *pgxpool.Pool
	q    *model.Queries
}

// NewRepository constructs a search Repository backed by pgxpool and sqlc Queries.
func NewRepository(pool *pgxpool.Pool, q *model.Queries) Repository {
	return &repo{pool: pool, q: q}
}

type dimFilter struct {
	dim string
	val *int
}

// SearchCafesInDB searches cafes with FTS/ILIKE, city, dimension scores, max_stay, and cafe_is_open_at SQL pushdown.
func (r *repo) SearchCafesInDB(ctx context.Context, params CafeSearchParams) ([]CafeSearchRow, error) {
	conditions, values := buildSearchConditions(params)

	limit := params.Limit
	if limit <= 0 {
		limit = 100
	}
	values = append(values, limit)
	limitIdx := len(values)

	offsetClause := ""
	if params.Offset > 0 {
		values = append(values, params.Offset)
		offsetClause = fmt.Sprintf("\nOFFSET $%d", len(values))
	}

	sql := fmt.Sprintf(`
		SELECT id, name,
			ST_Y(location::geometry)::float8 AS lat,
			ST_X(location::geometry)::float8 AS lng,
			address, city, tz, opening_hours, price_range,
			google_place_id, apple_poi_id,
			created_by, visibility,
			work_stats, (gallery->0->>'card')::text AS cover
		FROM cafes
		WHERE %s
		ORDER BY name ASC, id ASC
		LIMIT $%d%s
	`, strings.Join(conditions, "\n  AND "), limitIdx, offsetClause)

	rows, err := r.pool.Query(ctx, sql, values...)
	if err != nil {
		return nil, dbutil.Wrap(ctx, "dal.search.SearchCafesInDB", err)
	}
	defer rows.Close()

	return scanCafeSearchRows(ctx, rows)
}

func scanCafeSearchRows(ctx context.Context, rows pgx.Rows) ([]CafeSearchRow, error) {
	var out []CafeSearchRow
	for rows.Next() {
		var (
			id            pgtype.UUID
			name          string
			lat, lng      float64
			address       pgtype.Text
			city          pgtype.Text
			tz            pgtype.Text
			openingHours  []byte
			priceRange    pgtype.Int4
			googlePlaceID pgtype.Text
			applePOIID    pgtype.Text
			createdBy     pgtype.UUID
			visibility    string
			workStats     []byte
			cover         pgtype.Text
		)
		if scanErr := rows.Scan(
			&id, &name, &lat, &lng, &address, &city, &tz, &openingHours, &priceRange,
			&googlePlaceID, &applePOIID, &createdBy, &visibility, &workStats, &cover,
		); scanErr != nil {
			return nil, dbutil.Wrap(ctx, "dal.search.SearchCafesInDB.Scan", scanErr)
		}
		var pr *int
		if priceRange.Valid {
			v := int(priceRange.Int32)
			pr = &v
		}
		var cb *string
		if createdBy.Valid {
			s := uuid.UUID(createdBy.Bytes).String()
			cb = &s
		}
		out = append(out, CafeSearchRow{
			ID:            uuid.UUID(id.Bytes).String(),
			Name:          name,
			Lat:           lat,
			Lng:           lng,
			Address:       textPtr(address),
			City:          textPtr(city),
			TZ:            textPtr(tz),
			OpeningHours:  openingHours,
			PriceRange:    pr,
			GooglePlaceID: textPtr(googlePlaceID),
			ApplePOIID:    textPtr(applePOIID),
			CreatedBy:     cb,
			Visibility:    visibility,
			WorkStats:     workStats,
			Cover:         textPtr(cover),
		})
	}
	if err := rows.Err(); err != nil {
		return nil, dbutil.Wrap(ctx, "dal.search.SearchCafesInDB.Rows", err)
	}
	return out, nil
}

func buildSearchConditions(params CafeSearchParams) ([]string, []any) {
	conditions := []string{"deleted_at IS NULL"}
	var values []any

	if vID, ok := parsePgUUID(params.ViewerID); ok {
		values = append(values, vID)
		conditions = append(conditions, fmt.Sprintf("(visibility = 'public' OR created_by = $%d)", len(values)))
	} else {
		conditions = append(conditions, "visibility = 'public'")
	}

	q := strings.TrimSpace(params.Q)
	values = append(values, nullableText(q))
	qIdx := len(values)
	conditions = append(conditions, fmt.Sprintf(
		"($%d::text IS NULL OR $%d::text = '' OR name ILIKE '%%' || $%d || '%%' OR to_tsvector('simple', name) @@ plainto_tsquery('simple', $%d))",
		qIdx, qIdx, qIdx, qIdx,
	))

	city := strings.TrimSpace(params.City)
	values = append(values, nullableText(city))
	cIdx := len(values)
	conditions = append(conditions, fmt.Sprintf(
		"($%d::text IS NULL OR $%d::text = '' OR lower(city) = lower($%d))",
		cIdx, cIdx, cIdx,
	))

	dims := []dimFilter{
		{dim: "wifi", val: params.FilterWifi},
		{dim: "outlets", val: params.FilterOutlets},
		{dim: "seats", val: params.FilterSeats},
		{dim: "temp", val: params.FilterTemp},
		{dim: "coffee", val: params.FilterCoffee},
	}
	for _, d := range dims {
		if d.val != nil {
			values = append(values, *d.val)
			conditions = append(conditions, fmt.Sprintf(
				"(CASE WHEN (work_stats->'dims'->'%s'->>'n')::numeric > 0 THEN ((work_stats->'dims'->'%s'->>'sum')::numeric / NULLIF((work_stats->'dims'->'%s'->>'n')::numeric, 0)) >= $%d ELSE false END)",
				d.dim, d.dim, d.dim, len(values),
			))
		}
	}

	if params.FilterOverall != nil {
		values = append(values, *params.FilterOverall)
		idx := len(values)
		conditions = append(conditions, fmt.Sprintf(
			"(CASE WHEN work_stats->>'experience_score' IS NOT NULL THEN (work_stats->>'experience_score')::numeric >= $%d WHEN (work_stats->'dims'->'overall'->>'n')::numeric > 0 THEN ((work_stats->'dims'->'overall'->>'sum')::numeric / NULLIF((work_stats->'dims'->'overall'->>'n')::numeric, 0)) >= $%d ELSE false END)",
			idx, idx,
		))
	}

	if len(params.AllowedMaxStays) > 0 {
		values = append(values, params.AllowedMaxStays)
		conditions = append(conditions, fmt.Sprintf(
			"(SELECT key FROM jsonb_each_text(CASE WHEN jsonb_typeof(work_stats->'policies'->'max_stay') = 'object' THEN work_stats->'policies'->'max_stay' ELSE '{}'::jsonb END) WHERE value ~ '^[0-9]+$' AND value::int > 0 ORDER BY value::int DESC, key ASC LIMIT 1) = ANY($%d::text[])",
			len(values),
		))
	}

	if params.OpenNow {
		instant := params.Instant
		if instant.IsZero() {
			instant = time.Now().UTC()
		}
		values = append(values, instant)
		conditions = append(conditions, fmt.Sprintf("cafe_is_open_at(opening_hours, tz, $%d::timestamptz)", len(values)))
	}

	return conditions, values
}

// CafesDataVersion returns "<count>:<max_epoch>" for cache invalidation (DG137-C).
func (r *repo) CafesDataVersion(ctx context.Context) (string, error) {
	v, err := r.q.GetCafesDataVersion(ctx)
	return dbutil.WrapWithResult(ctx, "dal.search.CafesDataVersion", v, err)
}

func parsePgUUID(raw string) (pgtype.UUID, bool) {
	parsed, err := uuid.Parse(raw)
	if err != nil {
		return pgtype.UUID{}, false
	}
	return pgtype.UUID{Bytes: parsed, Valid: true}, true
}

func textPtr(t pgtype.Text) *string {
	if !t.Valid {
		return nil
	}
	v := t.String
	return &v
}

func nullableText(s string) pgtype.Text {
	if s == "" {
		return pgtype.Text{}
	}
	return pgtype.Text{String: s, Valid: true}
}

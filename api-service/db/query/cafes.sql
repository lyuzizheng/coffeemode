-- name: AcquireAccountWriteLock :exec
SELECT pg_advisory_xact_lock(hashtextextended('account-write:' || $1::text, 0));

-- name: FindCafeByExternalID :one
SELECT id
FROM cafes
WHERE ((google_place_id IS NOT NULL AND google_place_id = sqlc.narg('google_place_id'))
   OR (apple_poi_id IS NOT NULL AND apple_poi_id = sqlc.narg('apple_poi_id')))
  AND deleted_at IS NULL
LIMIT 1;

-- name: CafeExistsPublic :one
SELECT 1::int
FROM cafes
WHERE id = $1
  AND deleted_at IS NULL
  AND visibility = 'public';

-- name: CafeExistsForViewer :one
SELECT 1::int
FROM cafes
WHERE id = $1
  AND deleted_at IS NULL
  AND (visibility = 'public' OR created_by = $2);

-- name: ListCafeSitemapEntries :many
SELECT id,
       coalesce((work_stats->>'updated_at')::timestamptz, updated_at)::timestamptz AS lastmod
FROM cafes
WHERE deleted_at IS NULL
  AND visibility = 'public'
  AND ((work_stats->>'n_checkins') IS NULL OR (work_stats->>'n_checkins')::int > 0)
ORDER BY lastmod DESC;

-- name: GetCafeVisibilityRow :one
SELECT id, created_by, visibility, deleted_at
FROM cafes
WHERE id = $1;

-- name: UpdateCafeVisibility :execrows
UPDATE cafes
SET visibility = $2,
    updated_at = now()
WHERE id = $1
  AND created_by = $3
  AND deleted_at IS NULL;

-- name: InsertFirstCheckin :one
INSERT INTO checkins (cafe_id, user_id, is_creation, scores, max_stay, note, photos, visited_at)
VALUES ($1, $2, true, $3::jsonb, $4, $5, $6::jsonb, coalesce(sqlc.narg('visited_at')::timestamptz, now()))
RETURNING id;

-- name: SetCheckinPhotos :exec
UPDATE checkins
SET photos = $2::jsonb
WHERE id = $1;

-- name: AutoResolveNavigations :exec
UPDATE navigations
SET resolved = true,
    outcome = 'auto'
WHERE user_id = $1
  AND cafe_id = $2
  AND resolved = false;

-- name: LockCafeForDelete :one
SELECT id, created_by, deleted_at
FROM cafes
WHERE id = $1
FOR UPDATE;

-- name: CountOtherUsersLiveCheckins :one
SELECT count(*)::int AS count
FROM checkins
WHERE cafe_id = $1
  AND deleted_at IS NULL
  AND user_id <> $2;

-- name: LockCallerLiveCheckins :many
SELECT id, photos
FROM checkins
WHERE cafe_id = $1
  AND user_id = $2
  AND deleted_at IS NULL
FOR UPDATE;

-- name: SoftDeleteCallerCheckins :exec
UPDATE checkins
SET deleted_at = now(),
    updated_at = now()
WHERE cafe_id = $1
  AND user_id = $2
  AND deleted_at IS NULL;

-- name: PurgeCafeGalleryBySourceIDs :exec
UPDATE cafes
SET gallery = coalesce(
      (SELECT jsonb_agg(elem)
       FROM jsonb_array_elements(coalesce(gallery, '[]'::jsonb)) elem
       WHERE elem->'source'->>'id' IS NULL
          OR NOT (elem->'source'->>'id' = ANY($2::text[]))),
      '[]'::jsonb
    ),
    updated_at = now()
WHERE id = $1;

-- name: TransferCafeOwnership :exec
UPDATE cafes
SET created_by = $2,
    updated_at = now()
WHERE id = $1
  AND created_by = $3;

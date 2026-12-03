-- name: AcquireCreateCheckInLock :exec
SELECT pg_advisory_xact_lock(hashtext($1::text || ':' || $2::text));

-- name: SelectIdempotentCheckIn :one
SELECT id
FROM checkins
WHERE user_id = $1
  AND idempotency_key = $2
LIMIT 1;

-- name: SelectRecentCheckIn :one
SELECT id
FROM checkins
WHERE cafe_id = $1
  AND user_id = $2
  AND deleted_at IS NULL
  AND visited_at > now() - ($3::int * interval '1 hour')
ORDER BY visited_at DESC
LIMIT 1;

-- name: InsertRegularCheckIn :one
INSERT INTO checkins (cafe_id, user_id, is_creation, scores, max_stay, note, photos, visited_at, idempotency_key)
VALUES (
  $1,
  $2,
  false,
  $3::jsonb,
  sqlc.narg('max_stay'),
  sqlc.narg('note'),
  $4::jsonb,
  coalesce(sqlc.narg('visited_at')::timestamptz, now()),
  sqlc.narg('idempotency_key')
)
ON CONFLICT (user_id, idempotency_key) WHERE idempotency_key IS NOT NULL DO NOTHING
RETURNING id;

-- name: GetLastCheckInForCafe :one
SELECT id,
       scores,
       max_stay,
       note,
       visited_at,
       coalesce((SELECT jsonb_agg(p - 'by') FROM jsonb_array_elements(photos) p), '[]'::jsonb)::jsonb AS photos
FROM checkins
WHERE user_id = $1
  AND cafe_id = $2
  AND deleted_at IS NULL
ORDER BY visited_at DESC
LIMIT 1;

-- name: GetCheckInCafeID :one
SELECT cafe_id
FROM checkins
WHERE id = $1;

-- name: GetCheckInOwner :one
SELECT user_id, deleted_at
FROM checkins
WHERE id = $1;

-- name: LockCheckInForUpdate :one
SELECT id, cafe_id, user_id, is_creation, scores, max_stay, note, photos, visited_at, deleted_at
FROM checkins
WHERE id = $1
FOR UPDATE;

-- name: SoftDeleteCheckIn :exec
UPDATE checkins
SET deleted_at = now(),
    updated_at = now()
WHERE id = $1;

-- name: RemoveGalleryPhotos :exec
UPDATE cafes
SET gallery = coalesce(
      (SELECT jsonb_agg(elem)
       FROM jsonb_array_elements(coalesce(gallery, '[]'::jsonb)) elem
       WHERE NOT (elem->'source'->>'id' = $2::text AND elem->>'id' = ANY($3::text[]))),
      '[]'::jsonb
    ),
    updated_at = now()
WHERE id = $1;

-- name: GetCheckInLikesCount :one
SELECT likes_count
FROM checkins
WHERE id = $1;

-- name: LockCafeForUpdate :one
SELECT id
FROM cafes
WHERE id = $1
FOR UPDATE;

-- name: LockCafeWorkStatsForUpdate :one
SELECT work_stats
FROM cafes
WHERE id = $1
FOR UPDATE;

-- name: ListLiveCheckInsByCafeForStats :many
SELECT id, cafe_id, user_id, scores, max_stay, likes_count, visited_at, created_at
FROM checkins
WHERE cafe_id = $1
  AND deleted_at IS NULL
ORDER BY visited_at DESC, created_at DESC, id DESC;

-- name: ListLiveCheckInsByCafeAndUserForStats :many
SELECT id, cafe_id, user_id, scores, max_stay, likes_count, visited_at, created_at
FROM checkins
WHERE cafe_id = $1
  AND user_id = $2
  AND deleted_at IS NULL
ORDER BY visited_at DESC, created_at DESC, id DESC;

-- name: CountLiveCheckInsByCafe :one
SELECT count(*)::int AS n
FROM checkins
WHERE cafe_id = $1
  AND deleted_at IS NULL;

-- name: UpdateCafeWorkStats :exec
UPDATE cafes
SET work_stats = $1::jsonb,
    updated_at = now()
WHERE id = $2;

-- name: ListLiveCafeIDs :many
SELECT id
FROM cafes
WHERE deleted_at IS NULL;

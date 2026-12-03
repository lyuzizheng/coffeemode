-- name: GetProfileByID :one
SELECT
  id,
  display_name,
  avatar_url,
  coalesce(current_city, sqlc.arg(default_city)::text)::text AS current_city,
  current_city_name,
  (last_location IS NOT NULL)::bool AS has_last_location,
  coalesce(ST_Y(last_location::geometry), 0)::float8 AS last_lat,
  coalesce(ST_X(last_location::geometry), 0)::float8 AS last_lng,
  onboarded,
  created_at,
  show_public_identity,
  public_handle,
  identity_consented_at,
  public_handle_changed_at
FROM profiles
WHERE id = sqlc.arg(id)::uuid;

-- name: GetUserStats :one
SELECT
  count(DISTINCT ch.cafe_id) FILTER (WHERE ch.deleted_at IS NULL AND c.deleted_at IS NULL)::bigint AS cafes_count,
  count(ch.id) FILTER (WHERE ch.deleted_at IS NULL)::bigint AS checkins_count
FROM checkins ch
LEFT JOIN cafes c ON c.id = ch.cafe_id
WHERE ch.user_id = sqlc.arg(user_id)::uuid;

-- name: GetProfileIdentity :one
SELECT
  id,
  display_name,
  show_public_identity,
  public_handle,
  identity_consented_at,
  public_handle_changed_at
FROM profiles
WHERE id = sqlc.arg(id)::uuid
FOR UPDATE;

-- name: IsPublicHandleTakenByOther :one
SELECT id
FROM profiles
WHERE public_handle = sqlc.arg(public_handle)::text
  AND id != sqlc.arg(user_id)::uuid
LIMIT 1;

-- name: IsPublicHandleTaken :one
SELECT id
FROM profiles
WHERE public_handle = sqlc.arg(public_handle)::text
LIMIT 1;

-- name: UpdateProfileIdentity :one
UPDATE profiles
SET show_public_identity = sqlc.arg(show_public_identity)::bool,
    public_handle = sqlc.narg(public_handle)::text,
    identity_consented_at = sqlc.narg(identity_consented_at)::timestamptz,
    public_handle_changed_at = sqlc.narg(public_handle_changed_at)::timestamptz
WHERE id = sqlc.arg(id)::uuid
RETURNING id, display_name, show_public_identity, public_handle, identity_consented_at, public_handle_changed_at;

-- name: LockAccountScope :many
SELECT c.id AS cafe_id, ci.id AS checkin_id
FROM cafes c
LEFT JOIN checkins ci
  ON ci.cafe_id = c.id AND ci.user_id = sqlc.arg(user_id)::uuid AND ci.deleted_at IS NULL
WHERE c.created_by = sqlc.arg(user_id)::uuid OR ci.id IS NOT NULL
ORDER BY c.id, ci.id
FOR UPDATE OF c;

-- name: TombstoneUserCheckIns :many
UPDATE checkins
SET deleted_at = coalesce(deleted_at, now()),
    user_id = NULL,
    updated_at = now()
WHERE user_id = sqlc.arg(user_id)::uuid
RETURNING photos;

-- name: TransferUserCafesToService :execrows
UPDATE cafes
SET created_by = sqlc.arg(service_account_id)::uuid,
    updated_at = now()
WHERE created_by = sqlc.arg(user_id)::uuid;

-- name: DeleteUserCheckInLikes :exec
DELETE FROM checkin_likes WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: DeleteUserNavigations :exec
DELETE FROM navigations WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: DeleteUserImageUploadIntents :exec
DELETE FROM image_upload_intents WHERE user_id = sqlc.arg(user_id)::uuid;

-- name: DeleteUserProfile :exec
DELETE FROM profiles WHERE id = sqlc.arg(user_id)::uuid;

-- name: DeleteAuthUser :exec
DELETE FROM auth_user WHERE id = sqlc.arg(user_id)::uuid;

-- name: ListExportCheckIns :many
SELECT id, cafe_id, visited_at, scores, max_stay, note, photos,
       is_creation, likes_count, created_at, updated_at, deleted_at
FROM checkins
WHERE user_id = sqlc.arg(user_id)::uuid
ORDER BY visited_at DESC;

-- name: ListExportCafesCreated :many
SELECT id, name, city, address,
       ST_Y(location::geometry)::float8 AS lat,
       ST_X(location::geometry)::float8 AS lng,
       visibility, created_at
FROM cafes
WHERE created_by = sqlc.arg(user_id)::uuid
ORDER BY created_at DESC;

-- name: ListExportNavigations :many
SELECT id, cafe_id, resolved, outcome, ask_count, last_asked_at, created_at
FROM navigations
WHERE user_id = sqlc.arg(user_id)::uuid
ORDER BY created_at DESC;

-- name: ListExportCheckInLikes :many
SELECT id, checkin_id, created_at
FROM checkin_likes
WHERE user_id = sqlc.arg(user_id)::uuid
ORDER BY created_at DESC;

-- name: ListExportImageUploadIntents :many
SELECT image_uuid, created_at
FROM image_upload_intents
WHERE user_id = sqlc.arg(user_id)::uuid
ORDER BY created_at DESC;

-- name: RecordUploadIntent :exec
INSERT INTO image_upload_intents (image_uuid, user_id)
VALUES ($1, $2);

-- name: CheckUploadIntents :many
SELECT image_uuid
FROM image_upload_intents
WHERE user_id = $1
  AND image_uuid = ANY($2::uuid[])
  AND created_at > now() - interval '1 hour';

-- name: ConsumeUploadIntents :many
DELETE FROM image_upload_intents
WHERE user_id = $1
  AND image_uuid = ANY($2::uuid[])
  AND created_at > now() - interval '1 hour'
RETURNING image_uuid;

-- name: SelectPhotoReferences :many
SELECT DISTINCT (elem->>'id')::text AS id
FROM (
    SELECT gallery AS arr FROM cafes WHERE deleted_at IS NULL AND gallery IS NOT NULL
    UNION ALL
    SELECT photos AS arr FROM checkins WHERE photos IS NOT NULL
) t,
jsonb_array_elements(t.arr) elem
WHERE elem->>'id' = ANY($1::text[]);

-- name: SelectLivePhotoReferences :many
SELECT DISTINCT (elem->>'id')::text AS id
FROM (
    SELECT gallery AS arr FROM cafes WHERE deleted_at IS NULL AND gallery IS NOT NULL
    UNION ALL
    SELECT photos AS arr FROM checkins WHERE deleted_at IS NULL AND photos IS NOT NULL
) t,
jsonb_array_elements(t.arr) elem
WHERE elem->>'id' = ANY($1::text[]);

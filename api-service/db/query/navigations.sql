-- name: RecordNavigation :one
INSERT INTO navigations (cafe_id, user_id)
SELECT sqlc.arg(cafe_id)::uuid, sqlc.arg(user_id)::uuid
WHERE EXISTS (
  SELECT 1 FROM cafes
  WHERE cafes.id = sqlc.arg(cafe_id)::uuid
    AND cafes.deleted_at IS NULL
    AND (cafes.visibility = 'public' OR cafes.created_by = sqlc.arg(user_id)::uuid)
)
ON CONFLICT (user_id, cafe_id) WHERE resolved = false
DO UPDATE SET
  created_at = now(),
  ask_count = 0,
  last_asked_at = NULL
RETURNING id, resolved, created_at;

-- name: NextNavigationPrompt :one
SELECT n.id, n.created_at, c.id AS cafe_id, c.name AS cafe_name, coalesce(c.gallery->0->>'card', '')::text AS cafe_cover
FROM navigations n
JOIN cafes c ON c.id = n.cafe_id
WHERE n.user_id = sqlc.arg(user_id)::uuid
  AND n.resolved = false
  AND n.ask_count <= sqlc.arg(max_reasks)::int
  AND n.created_at <= now() - sqlc.arg(min_age_hours)::float8 * interval '1 hour'
  AND n.created_at > now() - sqlc.arg(expiry_days)::float8 * interval '1 day'
  AND (n.last_asked_at IS NULL OR n.last_asked_at <= now() - sqlc.arg(reask_delay_hours)::float8 * interval '1 hour')
  AND c.deleted_at IS NULL
  AND (c.visibility = 'public' OR c.created_by = sqlc.arg(user_id)::uuid)
ORDER BY n.created_at DESC
LIMIT 1;

-- name: ResolveNavigationStack :execrows
UPDATE navigations
SET resolved = true, outcome = sqlc.arg(outcome)::text
WHERE resolved = false
  AND user_id = sqlc.arg(user_id)::uuid
  AND cafe_id = (
    SELECT cafe_id FROM navigations
    WHERE id = sqlc.arg(id)::uuid AND user_id = sqlc.arg(user_id)::uuid AND resolved = false
  );

-- name: DeferNavigationStack :execrows
UPDATE navigations
SET ask_count = ask_count + 1,
    last_asked_at = now(),
    resolved = (ask_count + 1 > sqlc.arg(max_reasks)::int),
    outcome = CASE WHEN ask_count + 1 > sqlc.arg(max_reasks)::int THEN 'auto' ELSE outcome END
WHERE resolved = false
  AND user_id = sqlc.arg(user_id)::uuid
  AND cafe_id = (
    SELECT cafe_id FROM navigations
    WHERE id = sqlc.arg(id)::uuid AND user_id = sqlc.arg(user_id)::uuid AND resolved = false
  );

-- name: GetNavigationOutcome :one
SELECT outcome FROM navigations WHERE id = sqlc.arg(id)::uuid AND user_id = sqlc.arg(user_id)::uuid;

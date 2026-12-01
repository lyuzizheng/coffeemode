-- name: Ping :one
SELECT 1::int AS ok;

-- name: ListActiveRuntimeConfig :many
SELECT key, value, updated_at
FROM runtime_config
WHERE key = ANY(sqlc.arg(keys)::text[])
ORDER BY key;

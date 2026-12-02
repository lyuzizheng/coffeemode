-- name: GetCafesDataVersion :one
SELECT (count(*)::text || ':' || coalesce(extract(epoch from max(updated_at))::text, '0'))::text AS version
FROM cafes;

-- name: FindSessionByToken :one
SELECT
    s.id,
    s.expires_at,
    s.updated_at,
    s.user_id,
    u.email,
    u.name,
    u.image
FROM auth_session s
JOIN auth_user u ON u.id = s.user_id
WHERE s.token = $1;

-- name: DeleteSessionByID :exec
DELETE FROM auth_session
WHERE id = $1;

-- name: DeleteSessionByToken :exec
DELETE FROM auth_session
WHERE token = $1;

-- name: RefreshSessionExpiry :execrows
UPDATE auth_session
SET expires_at = $2, updated_at = now()
WHERE id = $1;

-- name: IsBetaEmailAllowed :one
SELECT EXISTS (
    SELECT 1
    FROM beta_allowlist
    WHERE lower(email) = lower($1)
      AND revoked_at IS NULL
) AS allowed;

-- name: CreateRefreshToken :exec
INSERT INTO refresh_tokens (
    id, identity_id, family_id, token_hash, expires_at, revoked_at, replaced_by_id, created_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8
);

-- name: GetRefreshTokenByHashForUpdate :one
SELECT id, identity_id, family_id, token_hash, expires_at, revoked_at, replaced_by_id, created_at
FROM refresh_tokens
WHERE token_hash = $1
FOR UPDATE;

-- name: MarkRefreshTokenReplaced :exec
UPDATE refresh_tokens
SET revoked_at = $2,
    replaced_by_id = $3
WHERE id = $1;

-- name: RevokeRefreshTokenByHash :exec
UPDATE refresh_tokens
SET revoked_at = COALESCE(revoked_at, $2)
WHERE token_hash = $1;

-- name: RevokeRefreshTokenFamily :exec
UPDATE refresh_tokens
SET revoked_at = COALESCE(revoked_at, $2)
WHERE family_id = $1;

-- name: RevokeAllIdentityRefreshTokens :exec
UPDATE refresh_tokens
SET revoked_at = COALESCE(revoked_at, $2)
WHERE identity_id = $1;

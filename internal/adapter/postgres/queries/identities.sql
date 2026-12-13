-- name: CreateIdentity :exec
INSERT INTO identities (
    id, email, display_name, password_hash, status, created_at, updated_at, deactivated_at
) VALUES (
    $1, $2, $3, $4, $5, $6, $7, $8
);

-- name: GetIdentityByID :one
SELECT id, email, display_name, password_hash, status, created_at, updated_at, deactivated_at
FROM identities
WHERE id = $1;

-- name: GetIdentityByEmail :one
SELECT id, email, display_name, password_hash, status, created_at, updated_at, deactivated_at
FROM identities
WHERE email = $1;

-- name: CountIdentities :one
SELECT COUNT(*) FROM identities;

-- name: ListIdentityRoles :many
SELECT role
FROM identity_roles
WHERE identity_id = $1
ORDER BY role;

-- name: InsertIdentityRole :exec
INSERT INTO identity_roles (identity_id, role)
VALUES ($1, $2);

-- name: DeleteIdentityRoles :exec
DELETE FROM identity_roles
WHERE identity_id = $1;

-- name: ListActiveStewardIDsForUpdate :many
SELECT i.id
FROM identities i
JOIN identity_roles r ON r.identity_id = i.id
WHERE i.status = 'active' AND r.role = 'steward'
FOR UPDATE OF i;

-- name: UpdateIdentityUpdatedAt :exec
UPDATE identities
SET updated_at = $2
WHERE id = $1;

-- name: DeactivateIdentity :exec
UPDATE identities
SET status = 'deactivated',
    updated_at = $2,
    deactivated_at = $2
WHERE id = $1;

-- name: CountIdentitiesFiltered :one
SELECT COUNT(*)
FROM identities i
WHERE ($1::text = '' OR i.status = $1)
  AND ($2::text = '' OR EXISTS (
      SELECT 1 FROM identity_roles r
      WHERE r.identity_id = i.id AND r.role = $2
  ));

-- name: ListIdentitiesFiltered :many
SELECT i.id, i.email, i.display_name, i.password_hash, i.status, i.created_at, i.updated_at, i.deactivated_at
FROM identities i
WHERE ($1::text = '' OR i.status = $1)
  AND ($2::text = '' OR EXISTS (
      SELECT 1 FROM identity_roles r
      WHERE r.identity_id = i.id AND r.role = $2
  ))
ORDER BY i.created_at ASC, i.id ASC
LIMIT $3 OFFSET $4;

-- name: ListRolesByIdentityIDs :many
SELECT identity_id, role
FROM identity_roles
WHERE identity_id = ANY($1::uuid[])
ORDER BY identity_id, role;

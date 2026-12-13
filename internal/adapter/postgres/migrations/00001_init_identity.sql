-- +goose Up
-- +goose StatementBegin
CREATE TABLE identities (
    id             UUID PRIMARY KEY,
    email          TEXT NOT NULL UNIQUE,
    display_name   TEXT NOT NULL,
    password_hash  TEXT NOT NULL,
    status         TEXT NOT NULL CHECK (status IN ('active', 'deactivated')),
    created_at     TIMESTAMPTZ NOT NULL,
    updated_at     TIMESTAMPTZ NOT NULL,
    deactivated_at TIMESTAMPTZ
);

CREATE TABLE identity_roles (
    identity_id UUID NOT NULL REFERENCES identities(id) ON DELETE CASCADE,
    role        TEXT NOT NULL CHECK (role IN ('steward', 'master_smith', 'smith', 'patron')),
    PRIMARY KEY (identity_id, role)
);

CREATE INDEX idx_identity_roles_role ON identity_roles (role);

CREATE TABLE refresh_tokens (
    id             UUID PRIMARY KEY,
    identity_id    UUID NOT NULL REFERENCES identities(id) ON DELETE CASCADE,
    family_id      UUID NOT NULL,
    token_hash     TEXT NOT NULL UNIQUE,
    expires_at     TIMESTAMPTZ NOT NULL,
    revoked_at     TIMESTAMPTZ,
    replaced_by_id UUID REFERENCES refresh_tokens(id),
    created_at     TIMESTAMPTZ NOT NULL
);

CREATE INDEX idx_refresh_tokens_identity_id ON refresh_tokens (identity_id);
CREATE INDEX idx_refresh_tokens_family_id ON refresh_tokens (family_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS refresh_tokens;
DROP TABLE IF EXISTS identity_roles;
DROP TABLE IF EXISTS identities;
-- +goose StatementEnd

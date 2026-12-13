# Slice 1 Plan: `rivendell-forge-identity` (Go)

> Working implementation checklist for [Spec 001](../../rivendell-forge-docs/specs/001-identity-service.md).

## Checklist

- [x] Initialize git repository (`--object-format=sha256`), `go.mod`, `buf.gen.yaml`, `sqlc.yaml`, `Makefile`
- [x] Generate Protobuf Go types (`internal/gen/proto/`) from `../rivendell-forge-docs/proto`
- [x] Write Postgres goose migration + `sqlc` queries and generate `internal/adapter/postgres/sqlcgen/`
- [x] Implement pure core (`internal/domain/`, `internal/app/`) with `UnitOfWork` port and fast unit tests (in-memory fakes)
- [x] Implement outbound adapters:
  - [x] `internal/adapter/crypto` (Argon2id, Ed25519 JWT + JWKS, SHA-256 refresh tokens) + unit tests
  - [x] `internal/adapter/postgres` (`pgx/v5`, `sqlc`, embedded `goose`, `UnitOfWork`)
  - [x] `internal/adapter/nats` (JetStream `FORGE_IDENTITY` stream + Protobuf publisher)
- [x] Implement inbound HTTP adapter (`internal/adapter/http`, stdlib `net/http` + `log/slog`, JWT/RBAC middleware)
- [x] Implement composition root (`cmd/identity/main.go`: config, migrations, steward bootstrap, `--healthcheck`, graceful shutdown)
- [x] Add multi-stage slim `Containerfile` (`CGO_ENABLED=0` → `gcr.io/distroless/static-debian12:nonroot`)
- [x] Run unit tests (`go test -race ./...`), integration tests (`go test -race -tags=integration ./...`), and container build verification

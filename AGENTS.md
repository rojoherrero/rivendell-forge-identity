# `rivendell-forge-identity` Agent Guidelines

> **Status: On Hold (Maintenance-Only — Bug & Security Fixes Only)** — Per [`../rivendell-forge-docs/docs/adr/0015-consolidate-backend-to-go-and-rust.md`](../rivendell-forge-docs/docs/adr/0015-consolidate-backend-to-go-and-rust.md), this Go implementation is on hold pending a full **Rust** rewrite in **Slice 13** (`../rivendell-forge-docs/dev/roadmap.md`). Limit changes here to bug/security fixes only — do **not** add new features (such as `POST /v1/auth/register`, scheduled for Slice 15 after the Rust rewrite) or non-essential refactors.

Follow the shared engineering playbook and accepted ADRs in `../rivendell-forge-docs/`:
- Playbook: `../rivendell-forge-docs/AGENTS.md`
- Slice Spec: `../rivendell-forge-docs/specs/001-identity-service.md`
- OpenAPI Contract: `../rivendell-forge-docs/openapi/identity-v1.yaml`
- Protobuf Contracts: `../rivendell-forge-docs/proto/forge/identity/v1/events.proto`
- ADRs: `../rivendell-forge-docs/docs/adr/` (especially ADR 0003, ADR 0005, ADR 0006)

## Module Layout

Keep non-test, non-generated Go source files cohesive (one responsibility per file, hard ceiling **≤ 350 LOC**):

- **`internal/domain/`:** `identity.go`, `token.go`, `events.go`, `errors.go` (zero infrastructure imports).
- **`internal/app/`:**
  - `ports.go`, `context.go` — outbound port interfaces, `UnitOfWork`, clock, correlation ID helpers.
  - `auth_service.go` — login, refresh rotation & reuse detection (`rotateRefreshTokenTx`), logout, `/me`, JWKS/JWT delegation.
  - `identity_service.go` — `IdentityService`, create/get/list identities, shared `ensureNotLastActiveSteward` and `newEventMeta` helpers.
  - `identity_bootstrap.go` — idempotent `BootstrapSteward`.
  - `identity_lifecycle.go` — `UpdateRoles` and `DeactivateIdentity`.
- **`internal/adapter/http/`:** `server.go` (narrow `AuthUseCases`/`IdentityUseCases` interfaces, router, probes, JWKS), `dto.go`, `middleware.go`, `auth_handlers.go`, `identity_handlers.go`.
- **`internal/adapter/postgres/`:** `unit_of_work.go`, `identity_repo.go`, `refresh_token_repo.go`, `outbox_repo.go` (all backed by `sqlcgen.Querier`), `outbox_relay.go` (pure relay state machine), `migrate.go`.
- **`internal/adapter/nats/`:** `codec.go` (pure Protobuf encoding), `publisher.go` (JetStream publisher with narrow `jetStreamMsgPublisher` seam).
- **`internal/adapter/crypto/`:** `argon2.go`, `jwt.go`.
- **`cmd/identity/`:** `main.go` (wiring & lifecycle), `config.go` (env config & `--healthcheck`), `daily_log.go` (UTC-rolling JSONL writer).

## Local Rules & Quality Gates

- Keep `internal/domain` and `internal/app` free of HTTP, `pgx`, `nats`, and generated Protobuf imports.
- Never edit generated files under `internal/gen/proto/` or `internal/adapter/postgres/sqlcgen/` by hand—regenerate via `make gen-proto` / `make gen-sqlc`.
- Never log plaintext passwords, Argon2id hashes, private signing keys, or raw refresh tokens.
- Use clear, descriptive filenames (avoid cryptic abbreviations like `uow.go`; prefer `unit_of_work.go`).
- Quality gates:
  - `make vet` — `go vet ./...`
  - `make test` — `go test -race ./...`
  - `make coverage` — `go test -race -coverpkg=./internal/...,./cmd/...` filtered to `coverage/coverage.out` + `coverage/index.html`
  - `make build-image` — multi-stage `distroless/static-debian12:nonroot` OCI build

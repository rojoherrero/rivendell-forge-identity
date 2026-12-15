# Slice 4.3 Plan — `rivendell-forge-identity` Refactoring & Unit Test Coverage

> **Status:** Locked (via `/grill-me` on 2026-12-15)  
> **Parent Plan:** [slice-4-refactoring-plan.md](../../rivendell-forge-docs/dev/slice-4-refactoring-plan.md)  
> **Target Repo:** `rivendell-forge-identity` (Go 1.27)

---

## 1. Locked Design Decisions

1. **Coverage Tooling & Quality Gates (`Makefile`):**
   - Add `make coverage`: native host `go test -race -coverpkg=./internal/...,./cmd/... -coverprofile=coverage/raw.out ./...`, filter out `sqlcgen/` and `internal/gen/` while preserving the `mode: atomic` header into `coverage/coverage.out`, run `go tool cover -func=coverage/coverage.out`, and emit `coverage/index.html` via `go tool cover -html=coverage/coverage.out -o coverage/index.html`.
   - Add `make vet` (`go vet ./...`).
   - Add `coverage/` to both `.gitignore` and `.containerignore`.
   - Defer live `make test-integration` execution to Slice 4.5 (ephemeral `infra/compose.test.yml`); keep `//go:build integration` compilation verified via `go test -tags=integration -c ./internal/integration/...`.

2. **SOLID / SRP & DIP Decomposition (Hard Ceiling ≤ 350 LOC per non-test, non-generated file):**
   - **`sqlc.yaml` (`emit_interface: true`):** Regenerate `sqlcgen` via `make gen-sqlc` so `IdentityRepo`, `RefreshTokenRepo`, and `outboxEventWriter` depend on `sqlcgen.Querier` (DIP), making row mapping and Postgres error translation (`23505` → `ErrConflict`, `pgx.ErrNoRows` → `ErrNotFound`) fast to unit-test.
   - **`internal/adapter/http/` (`handler.go`, 539 LOC → 5 SRP files + DIP interfaces):**
     - `server.go` — narrow consumer-defined interfaces (`AuthUseCases`, `IdentityUseCases`), `Server`, `NewServer` (100% caller-compatible with `*app.AuthService` / `*app.IdentityService`), `Handler()` routes, `/healthz`, `/readyz`, `/.well-known/jwks.json`.
     - `dto.go` — all request/response DTO structs and `toIdentityResponse` / `toTokenPairResponse` mappers.
     - `middleware.go` — `requireAuth`, `claimsFromContext`, `withRequestLogging`, `withRecovery`, `statusRecorder`, `decodeJSON`, `writeJSON`, `writeDomainError`.
     - `auth_handlers.go` — `handleLogin`, `handleRefresh`, `handleLogout`, `handleMe`.
     - `identity_handlers.go` — `handleListIdentities`, `parseListIdentitiesFilter`, `handleCreateIdentity`, `handleGetIdentity`, `handleUpdateRoles`, `handleDeactivateIdentity`.
   - **`internal/app/` (`identity_service.go` 343 LOC & `auth_service.go` 244 LOC):**
     - `identity_service.go` — `CreateIdentityInput`, `IdentityService`, `NewIdentityService`, `CreateIdentity`, `GetIdentity`, `ListIdentities`, shared helpers (`ensureNotLastActiveSteward`, `newEventMeta`).
     - `identity_bootstrap.go` — `BootstrapSteward`.
     - `identity_lifecycle.go` — `UpdateRoles`, `DeactivateIdentity`.
     - `auth_service.go` — flatten 106-line `Refresh` by extracting `rotateRefreshTokenTx` & `revokeFamilyAndReject` helpers.
     - Split `service_test.go` (691 LOC) → `fakes_test.go`, `auth_service_test.go`, `identity_service_test.go`.
   - **`internal/adapter/postgres/` (`repositories.go` 380 LOC & `outbox_relay.go` 269 LOC):**
     - `unit_of_work.go` — `UnitOfWork`, `UnitOfWorkOption`, `WithOutboxNotify`, `NewUnitOfWork`, `WithinTx`.
     - `identity_repo.go` — `IdentityRepo` (backed by `sqlcgen.Querier`), `NewIdentityRepo`, `NewIdentityRepoWithQuerier`, shared `mapIdentityRow` helper.
     - `refresh_token_repo.go` — `RefreshTokenRepo` (backed by `sqlcgen.Querier`), `NewRefreshTokenRepo`, `NewRefreshTokenRepoWithQuerier`.
     - `outbox_repo.go` — `outboxEventWriter`, `outboxRecord`, `outboxBatchHandle`, `outboxBatchStore`, `pgOutboxStore`, `pgOutboxBatch`.
     - `outbox_relay.go` — pure `OutboxRelay` state machine + `backoffDuration` (zero raw SQL).
   - **`internal/adapter/nats/` (`publisher.go`, 164 LOC → 2 files):**
     - `codec.go` — `EncodedEvent`, `EncodeIdentityCreated`, `EncodeIdentityRolesUpdated`, `EncodeIdentityDeactivated`, `toProtoMeta`, `toProtoRoles`.
     - `publisher.go` — narrow `jetStreamPublisher` interface, `Publisher`, `NewPublisher`, `PublishIdentity*`, `PublishRaw`.
   - **`cmd/identity/` (`main.go`, 239 LOC → 2 files):**
     - `config.go` — `config`, `loadConfig`, `envOr`, `envDuration`, `runHealthcheck` (with injectable base URL / client helper for `httptest`).
     - `main.go` — process startup, logging setup, dependency wiring, graceful HTTP & OutboxRelay shutdown.

3. **Unit Test Expansion Targets (≥ 80% whole-repo & ≥ 90% on domain/app/non-DB adapters):**
   - `internal/adapter/http/handler_test.go`: full `httptest` coverage of all 12 endpoints, `X-Request-Id` propagation/generation, panic recovery (`withRecovery`), `requireAuth` missing/empty/invalid bearer, query filter validation, malformed/multi-object/unknown-field JSON, empty body on `deactivate`, and every `domain.Err*` → HTTP status mapping (`400`/`401`/`403`/`404`/`409`/`500`/`503`).
   - `internal/adapter/crypto/crypto_test.go`: `NewEd25519TokenIssuer` validation/defaults, `ParseEd25519PrivateKey` (PEM PKCS#8, non-Ed25519 PEM, bad PEM, base64 32-byte seed, 64-byte key, rawURL base64, invalid base64/length), `VerifyAccessToken` (expired, tampered, wrong alg, unknown kid, bad sub UUID, invalid role), `NewRefreshToken` + `HashRefreshToken`, `Argon2idHasher.Verify` malformed/version/params/base64 error paths.
   - `internal/adapter/nats/publisher_test.go`: all 3 Protobuf roundtrips (`EncodeIdentity*`), all role mappings including unspecified default, `PublishRaw` header verification (`Nats-Msg-Id`, `X-Event-Type`, optional `X-Correlation-Id`) & publish error wrapping via fake `jetStreamPublisher`.
   - `internal/adapter/postgres/repositories_test.go` + expanded `outbox_relay_test.go`: `IdentityRepo` (duplicate `23505` → `ErrConflict`, `ErrNoRows` → `ErrNotFound`, filtered `List` empty/populated + role hydration, `ReplaceRoles`, `Deactivate`, `Count`, `ListActiveStewardIDsForUpdate`), `RefreshTokenRepo` (all methods + `ErrNoRows`), `outboxEventWriter` (all 3 event types + zero timestamp fallback + insert error), `OutboxRelay.Run` (notify channel, poll ticker, cancellation, store error logging, `MarkPublished`/`MarkFailed` errors, `backoffDuration` negative/overflow).
   - `internal/app/{auth_service_test.go,identity_service_test.go}` + `internal/domain/domain_test.go`: expired/deactivated/unknown-user refresh & login, `GetMe` not-found/deactivated, `Logout` validation/revocation, `CorrelationIDFromContext` propagation, `ValidationError.Unwrap`, `ParseRole`/`ParseStatus`/`NormalizeEmail`/`ValidateDisplayName`/`ValidatePassword`/`RolesEqual` edge cases.
   - `cmd/identity/{config_test.go,daily_log_test.go}`: `loadConfig` defaults & overrides, `envDuration` valid/invalid, `runHealthcheck` (`200` → `0`, `500` → `1`, unreachable → `1`), `dailyFileWriter` unwritable dir, double `Close()`, write after `Close()`.

---

## 2. Execution Plan (with Explicit Git Approval Gates)

### Step 1 — Coverage Tooling, `make vet`, & Baseline
- [x] Add `make coverage` and `make vet` to `Makefile`; add `coverage/` to `.gitignore` and `.containerignore`.
- [x] Run `make coverage` and record baseline metrics (12 unit tests; whole-repo statement coverage **30.0%** excluding `sqlcgen/` & `internal/gen/`; `http` 0%, `nats` 0%, `repositories.go` 0%, `auth_service` 55–65%, `identity_service` 67–82%).

### Step 2 — `sqlc` Interface Generation, Characterization Tests & SOLID Refactor
- [x] Enable `emit_interface: true` in `sqlc.yaml` and regenerate `sqlcgen` (`make gen-sqlc`).
- [x] Perform all SOLID/SRP & DIP splits across `http`, `app`, `postgres` (`unit_of_work.go`, `identity_repo.go`, `refresh_token_repo.go`, `outbox_repo.go`, `outbox_relay.go`), `nats`, and `cmd/identity`, keeping every non-test, non-generated source file strictly **≤ 350 LOC** (max **252 LOC** in `auth_service.go`).
- [x] Verify `make vet`, `make test`, and `go test -tags=integration -c ./internal/integration/...` pass.

### Step 3 — Expanded Unit Tests, Verification, & Docs
- [x] Split `internal/app/service_test.go` into `fakes_test.go`, `auth_service_test.go`, `identity_service_test.go` and add full unit suites across `http`, `crypto`, `nats`, `postgres`, `app`, `domain`, and `cmd/identity`.
- [x] Verify `make vet`, `make test`, `make coverage` (whole-repo **30.0% → 80.04%** statements [+50.04 pp]; `internal/` **87.61%**), `go test -tags=integration -c ./internal/integration/...`, and `make build-image` (`localhost/rivendell-forge-identity:local`).
- [x] Update `AGENTS.md`, `README.md`, `dev/slice-4.3-plan.md`, `dev/work-log.md`, and sibling `../rivendell-forge-docs/dev/{progress-log.md,slice-4-refactoring-plan.md}`.
- [ ] Present full diff summary & metrics for explicit user review and commit/push approval.

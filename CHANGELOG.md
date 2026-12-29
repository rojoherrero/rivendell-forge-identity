# Changelog — `rivendell-forge-identity`

Reverse-chronological record of completed slices, refactors, verification results, and metrics for the Identity Service (Go).

---

## 2026-12-29 — Slice 21 Wave 3: Local Native Runner (`make run-local`)

### Summary of Changes
- **Local Native Target (`Makefile`):** Added `run-local` to `.PHONY` with overridable `LOCAL_SECRETS_DIR`, `LOCAL_DATABASE_PASSWORD`, `LOCAL_BOOTSTRAP_STEWARD_EMAIL`, `LOCAL_BOOTSTRAP_STEWARD_PASSWORD`, and `LOCAL_JWT_SIGNING_PRIVATE_KEY_FILE` defaults, a fail-fast check for a missing/empty JWT signing key file pointing to `../rivendell-forge-docs/infra/up.sh --deps-only`, and `go run ./cmd/identity` wired against `config/default.yaml` (local Postgres `:5432`, NATS `:4222`).
- **Documentation (`README.md`):** Updated Local Development instructions for the `../rivendell-forge-docs/infra/up.sh --deps-only` + `make run-local` workflow.

### Verification & Metrics
- **Make dry-run (`make -n run-local`):** Verified target expansion and env var wiring.
- **Vet & Unit Tests:** `make vet` clean; `make test` (`-race`) all packages green.

---

## 2026-12-26 — Slice 10 Wave 2: Surgical Security Patch & Readable Go HTML Coverage

### Summary of Changes
- **Login Timing Side-Channel Guard (`internal/app/auth_service.go`):** Precomputed `dummyPasswordHash` once in `NewAuthService` (with static Argon2id fallback) and executed `hasher.Verify(password, s.dummyPasswordHash)` on `domain.ErrNotFound` in `Login` to equalize response timing between existing and unknown emails (+ unit test `TestLoginUnknownEmailRunsDummyPasswordVerify`).
- **JWT Expiration & Nil-Claim Guards (`internal/adapter/crypto/jwt.go`):** Added `jwt.WithExpirationRequired()` to `Ed25519TokenIssuer.VerifyAccessToken` and nil-guarded `parsedClaims.ExpiresAt` / `parsedClaims.IssuedAt` before dereferencing `.Time` (+ unit tests for missing `exp` and missing `iat`).
- **Coverage Tooling (`Makefile`):** Wired shared `../rivendell-forge-docs/scripts/go-cover-html` into `make coverage` (generating `coverage/index.html` summary + per-file source pages while preserving `coverage/coverage.out` and `update-coverage-badge.sh`).

### Verification & Metrics
- **Vet & Unit Tests:** `make vet` clean; `make test` (`-race`) all packages green.
- **Coverage (`make coverage`):** **83.7%** whole-repo statements (`1282/1531`, on-hold service — no coverage target bump pending Slice 13 Rust rewrite).
- **Integration (`make test-integration`):** PASS against ephemeral `infra/compose.test.yml` (`internal/integration` `1.423s`).
- **OCI Image (`make build-image`):** `localhost/rivendell-forge-identity:local` built cleanly.

---

## 2026-12-20 — Slice 6.2: OpenTelemetry Distributed Tracing & OTLP Structured Logs

### Summary of Changes
- **Configuration (`config/default.yaml`, `internal/config/`):**
  - Added `observability:` block (`service_name: rivendell-forge-identity`, `otlp_endpoint: ""`, `sampler: parentbased_always_on`, `sampler_arg: 1.0`) to `config/default.yaml` and `ObservabilityConfig` to `schema.go` (including non-secret startup log summary).
  - Added Layer-3 env overrides (`OTEL_SERVICE_NAME`, `OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_TRACES_SAMPLER`, `OTEL_TRACES_SAMPLER_ARG`) in `env.go` and strict sampler/range/URL validation in `validate.go` (+ unit tests).
- **Observability Package (`internal/observability/`, `go.mod`):**
  - Added OpenTelemetry Go v1.48.0 dependencies (`otel`, `sdk`, `otlptracehttp`, `otlploghttp`, `sdk/log`, `otelslog`).
  - Implemented `tracer.go` (global W3C `TraceContext` + `Baggage`, silent `noop.NewTracerProvider()` when `otlp_endpoint == ""`, batched OTLP/HTTP Protobuf `<endpoint>/v1/traces` + 6-sampler factory), `logs.go` (OTLP/HTTP Protobuf `<endpoint>/v1/logs` via `otelslog`), `propagation.go` (`CaptureTraceContext`, `ExtractTraceContext`, `InjectTraceHeaders`), and `log_handler.go` (`TraceLogHandler` injecting top-level `trace_id`/`span_id` on active spans + `MultiHandler` teeing local JSONL and OTLP logs), with unit tests in `observability_test.go` and `logs_test.go`.
- **Adapter Instrumentation & Wiring (Zero OTel Imports in `internal/domain/` or `internal/app/`):**
  - `internal/adapter/http/{tracing.go,middleware.go,server.go,tracing_test.go}`: Extracted W3C headers, excluded `/healthz` and `/readyz`, recorded `http.request.method`, `url.path`/`http.route`, `http.response.status_code`, `forge.request_id`, and `5xx` errors; ordered `withRequestID` → `withTracing` → `withRequestLogging` → `withRecovery`.
  - `internal/adapter/postgres/migrations/00003_outbox_trace_context.sql`, `queries/outbox.sql`, `sqlcgen/`, `outbox_repo.go`, `outbox_relay.go`: Persisted `traceparent`/`tracestate` on `outbox_events` at enqueue and emitted `PRODUCER` spans (`<subject> publish`) in the relay.
  - `internal/adapter/nats/publisher.go`: Injected lowercase W3C `traceparent`/`tracestate` headers alongside `Nats-Msg-Id` (omitting empty keys).
  - `cmd/identity/main.go`: Wired `InitTracing`, `InitLogging`, `TraceLogHandler` + `MultiHandler`, and graceful shutdown flush.

### Metrics & Verification
- **Vet & unit tests:** `make vet` clean; `make test` (`-race`) all packages green.
- **Statement coverage (`make coverage`):** **83.7%** whole-repo (`internal/` + `cmd/`, up from 82.8%).
- **Max modified/new non-test file:** **246 LOC** (≤ 350 LOC; zero OTel imports in `internal/domain/` or `internal/app/`).
- **Integration (Vault-free & LGTM-free):** `make test-integration` (`go test -race -count=1 -tags=integration ./...`) all packages green against ephemeral `infra/compose.test.yml`.
- **Full-stack E2E (`infra/up.sh --observability` & default no-op):** Verified unified Tempo trace (`rivendell-forge-gateway` → `rivendell-forge-identity` HTTP + Outbox `PRODUCER` → `rivendell-forge-smiths`), correlated Loki OTLP logs, matching `trace_id`/`span_id` in `infra/logs/identity-2026-12-20.log`, `lgtm_data` restart persistence, and zero OTLP errors in default no-op mode.

---

## 2026-12-19 — Slice 5.2: Externalized YAML Configuration & `*_FILE` Secrets

### Summary of Changes
- **Baseline YAML & Container (`config/default.yaml`, `Containerfile`, `go.mod`):**
  - Added `gopkg.in/yaml.v3` and checked-in non-secret `config/default.yaml` (`server`, `database`, `nats`, `outbox`, `auth`, `logging`, `bootstrap`), baked into `/etc/forge/default.yaml` in the distroless `Containerfile`.
- **Dedicated `internal/config` Package (SRP + DIP):**
  - `schema.go` (205 LOC): Typed structs, strict YAML `Duration` decoding, `LoggingConfig.SlogLevel()`, and secret-redacting `Config.LogValue()` / `Config.String()`. Secret fields are excluded from YAML structs so `KnownFields(true)` rejects accidental plaintext secrets in YAML files.
  - `loader.go` (151 LOC): Strict disk-only lookup (`/etc/forge/default.yaml` → `./config/default.yaml`), `KnownFields(true)` + single-document YAML decoding, `CONFIG_FILE` overlay, and secret-free `LoadHealthcheckPort()`.
  - `env.go` (139 LOC): Strict layer-3 operational/secret env var overrides and trimmed layer-4 `*_FILE` secret readers (`DATABASE_PASSWORD_FILE`, `JWT_SIGNING_PRIVATE_KEY_FILE`, `BOOTSTRAP_STEWARD_PASSWORD_FILE`).
  - `validate.go` (202 LOC): Bounds/allowlist validation, percent-encoded Postgres DSN assembly (`DATABASE_URL` takes precedence over `database.*` + `DATABASE_PASSWORD[_FILE]`), fail-fast missing DB/JWT secrets (opt-in `ALLOW_EPHEMERAL_JWT_KEY=true`), and fail-fast partial bootstrap steward config.
  - Unit tests split cleanly by responsibility (`helpers_test.go`, `loader_test.go`, `env_test.go`, `validate_test.go`, `schema_test.go`) achieving **100.0%** statement coverage across `internal/config`.
- **Adapter & Entrypoint Wiring:**
  - `internal/adapter/crypto/jwt.go`: Added `WithIssuer` / `WithAudience` options on `NewEd25519TokenIssuer` (+ unit test).
  - `internal/adapter/postgres/outbox_relay.go`: Added `WithPublishTimeout`, `WithBaseBackoff`, `WithMaxBackoff` options (+ unit test).
  - `internal/adapter/nats/publisher.go`: Added `NewPublisherWithStream`.
  - `cmd/identity/main.go` & `cmd/identity/config.go`: Wired `config.LoadHealthcheckPort()`, `config.Load()`, `slog` level, `buildPoolConfig` (`database.max_connections` unless `pool_max_conns` is in DSN), NATS stream name, JWT issuer/audience, all 5 Outbox relay knobs, and all 5 HTTP server/shutdown timeouts.
  - Removed hardcoded `identity_dev_pass` fallback from `internal/integration/identity_integration_test.go` and updated `README.md`.

### Metrics & Verification
- **Statement coverage (`make coverage`):** **82.8%** whole-repo (`internal/` + `cmd/`, up from 80.04%; **100.0%** in `internal/config`).
- **Unit & vet:** `make vet` clean; `make test` (`-race`) all packages green.
- **Integration (Vault-free):** `make test-integration` green against ephemeral `infra/compose.test.yml` (`internal/integration` `1.39s`).
- **Container & OpenBao smoke test:** `make build-image` built `localhost/rivendell-forge-identity:local`; booted via `../rivendell-forge-docs/infra/up.sh --reset identity` with OpenBao-rendered `tmpfs` secrets; verified `--healthcheck`, `/readyz`, `/.well-known/jwks.json`, redacted startup logs, steward login, and identical Ed25519 JWKS + valid pre-restart access token on `/v1/auth/me` across `./up.sh --no-build identity` restart.

---

## 2026-12-18 — Slice 4.5: Ephemeral Integration Test Stack

- Wired `make test-integration` in `Makefile` to run `go test -race -count=1 -tags=integration ./...` via `../rivendell-forge-docs/infra/run-with-test-infra.sh` against the RAM-backed `tmpfs` test stack (`127.0.0.1:5433` Postgres + `127.0.0.1:4223` NATS JetStream).
- Verified `make test-integration` passes cleanly in isolation (`internal/integration` `1.38s`) and coexists safely alongside the running dev Compose stack without touching dev data.

---

## 2026-12-15 — Slice 4.3: Structural Refactoring & Unit Test Coverage

### Summary of Changes
- **Coverage Tooling & Quality Gates (`Makefile`):** Added native Go `make coverage` (`go test -race -coverpkg=./internal/...,./cmd/...` filtered to exclude `sqlcgen/` and `internal/gen/` while preserving `mode: atomic`, generating `coverage/coverage.out` and `coverage/index.html`) and `make vet` (`go vet ./...`). Added `coverage/` to `.gitignore` and `.containerignore`.
- **`sqlc` DIP Interface:** Enabled `emit_interface: true` in `sqlc.yaml` and regenerated `internal/adapter/postgres/sqlcgen/querier.go` via `make gen-sqlc`, decoupling `IdentityRepo`, `RefreshTokenRepo`, `outboxEventWriter`, and `pgOutboxBatch` onto `sqlcgen.Querier`.
- **SOLID / SRP & DIP Splits (zero wire-contract or DB-schema changes):**
  - `internal/adapter/http/handler.go` (**539 LOC**) → narrow consumer interfaces (`AuthUseCases`, `IdentityUseCases`) + 5 SRP files: `server.go` (99), `dto.go` (88), `middleware.go` (165), `auth_handlers.go` (65), `identity_handlers.go` (184).
  - `internal/app/identity_service.go` (**343 LOC**) → `identity_service.go` (144), `identity_bootstrap.go` (75), `identity_lifecycle.go` (123) with shared `ensureNotLastActiveSteward` and `newEventMeta` helpers; flattened `auth_service.go` (252) by extracting `rotateRefreshTokenTx` & `revokeFamilyAndReject`.
  - `internal/adapter/postgres/repositories.go` (**380 LOC**) & `outbox_relay.go` (**269 LOC**) → `unit_of_work.go` (66), `identity_repo.go` (200, with shared `mapIdentityRow`), `refresh_token_repo.go` (93), `outbox_repo.go` (155), and pure `outbox_relay.go` (172).
  - `internal/adapter/nats/publisher.go` (**164 LOC**) → `codec.go` (100) + `publisher.go` (76, with narrow `jetStreamMsgPublisher` seam).
  - `cmd/identity/main.go` (**239 LOC**) → `config.go` (73) + `main.go` (177).
- **Unit Test Expansion:** Split `internal/app/service_test.go` (691 LOC) into `fakes_test.go`, `auth_service_test.go`, `identity_service_test.go`; added full unit suites in `internal/domain/domain_test.go`, `internal/adapter/http/handler_test.go`, `internal/adapter/nats/publisher_test.go`, `internal/adapter/postgres/repositories_test.go`, `cmd/identity/config_test.go`, and expanded `internal/adapter/crypto/crypto_test.go`, `internal/adapter/postgres/outbox_relay_test.go`, and `cmd/identity/daily_log_test.go`.
- **Docs Updated:** Refreshed `AGENTS.md` and `README.md`.

### Metrics & Verification
- **Max non-test, non-generated source file:** **539 LOC → 252 LOC** (`internal/app/auth_service.go`); all 28 source files strictly ≤ 350 LOC.
- **Whole-repo (`internal/` + `cmd/`) statement coverage delta:** **30.0% → 80.04%** (+50.04 pp).
- **Per-package statement coverage:**
  - `internal/domain`: **100.00%**
  - `internal/adapter/crypto`: **95.05%**
  - `internal/adapter/http`: **90.35%**
  - `internal/app`: **88.93%**
  - `internal/adapter/postgres`: **79.46%**
  - `internal/adapter/nats`: **77.08%**
  - `cmd/identity`: **33.56%** (`config.go` 100%, `daily_log.go` ~90%, `main.go` entrypoint wiring excluded from unit execution)
  - **`internal/` total:** **87.61%**
- **Verification:** `make vet` clean, `make test` (`-race`) all green, `make coverage` (`coverage/index.html` + `coverage/coverage.out`), `go test -tags=integration -c -o /dev/null ./internal/integration/...` clean, `make build-image` (`localhost/rivendell-forge-identity:local`). *(Live Postgres/NATS `make test-integration` scheduled for isolated ephemeral execution in Slice 4.5.)*

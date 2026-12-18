# Work Log — `rivendell-forge-identity`

Chronological record of completed slices, refactors, verification results, and metrics for the Identity Service (Go).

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


---

## 2026-12-18 — Slice 4.5: Ephemeral Integration Test Stack

- Wired `make test-integration` in `Makefile` to run `go test -race -count=1 -tags=integration ./...` via `../rivendell-forge-docs/infra/run-with-test-infra.sh` against the RAM-backed `tmpfs` test stack (`127.0.0.1:5433` Postgres + `127.0.0.1:4223` NATS JetStream).
- Verified `make test-integration` passes cleanly in isolation (`internal/integration` `1.38s`) and coexists safely alongside the running dev Compose stack without touching dev data.

# `rivendell-forge-identity` (Go — Slice 1)

![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white) ![Coverage](https://img.shields.io/badge/coverage-83.7%25-brightgreen) ![Interface](https://img.shields.io/badge/interface-REST%20%C2%B7%20NATS%20%C2%B7%20OTel-6E56CF) ![License](https://img.shields.io/badge/license-MIT-blue)

Authentication, Ed25519 JWT/JWKS issuance, revocable refresh tokens, RBAC role management, and identity lifecycle events for **The Forge of Rivendell**.

- **Specification:** [Spec 001](https://github.com/rojoherrero/rivendell-forge-docs/blob/main/specs/001-identity-service.md)
- **OpenAPI Contract:** [identity-v1.yaml](https://github.com/rojoherrero/rivendell-forge-docs/blob/main/openapi/identity-v1.yaml)
- **Bruno Collection:** [bruno/identity-v1](https://github.com/rojoherrero/rivendell-forge-docs/blob/main/bruno/README.md)
- **Protobuf Events:** [events.proto](https://github.com/rojoherrero/rivendell-forge-docs/blob/main/proto/forge/identity/v1/events.proto)
- **Architecture:** Pragmatic Hexagonal Architecture + `UnitOfWork` ([ADR 0005](https://github.com/rojoherrero/rivendell-forge-docs/blob/main/docs/adr/0005-service-internal-architecture.md), [ADR 0006](https://github.com/rojoherrero/rivendell-forge-docs/blob/main/docs/adr/0006-go-service-stack-and-testing.md))

## Microservice Flow

```mermaid
flowchart LR
    Client["Client / Downstream Services"] -->|"REST/JSON (port 8081)"| HTTP["HTTP Adapter (stdlib net/http + slog)"]
    HTTP -->|"GET /.well-known/jwks.json"| Crypto["Crypto Adapter (Argon2id + Ed25519 JWT/JWKS)"]
    HTTP -->|"Bearer JWT + RBAC"| AuthSvc["App: AuthService (Login, Refresh, Logout, Me)"]
    HTTP -->|"Bearer JWT (steward)"| IdSvc["App: IdentityService (Bootstrap, Create, Roles, Deactivate)"]

    AuthSvc --> Domain["Domain Core (Entities, Roles, Invariants)"]
    IdSvc --> Domain

    AuthSvc --> Crypto
    IdSvc --> Crypto

    AuthSvc -->|"WithinTx"| UoW["UnitOfWork Port (pgx.Tx)"]
    IdSvc -->|"WithinTx"| UoW

    UoW --> PG["Postgres Adapter (pgx/v5 + sqlc + goose)"]
    PG --> DB[("PostgreSQL (schema: identity)")]

    IdSvc -->|"Domain Events"| NatsAd["NATS Adapter (Protobuf via Buf)"]
    NatsAd -->|"forge.identity.v1.*"| NATS["NATS JetStream (Stream: FORGE_IDENTITY)"]
    NATS -. "Async Consumption" .-> Smiths["Downstream Services (e.g., Smiths in Rust)"]
```

## Local Development

1. Start shared Postgres + NATS JetStream from `rivendell-forge-docs/infra/`:
   ```bash
   podman-compose -f ../rivendell-forge-docs/infra/compose.yml up -d postgres nats
   ```
2. Run the service natively (defaults load from `config/default.yaml`; secrets are supplied via env vars or `*_FILE` per [ADR 0011](https://github.com/rojoherrero/rivendell-forge-docs/blob/main/docs/adr/0011-config-and-secrets-vault.md)):
   ```bash
   DATABASE_PASSWORD=<identity_db_password> \
   ALLOW_EPHEMERAL_JWT_KEY=true \
   BOOTSTRAP_STEWARD_EMAIL=elrond@rivendell.elf \
   BOOTSTRAP_STEWARD_PASSWORD=mithril-steward-secret \
   go run ./cmd/identity
   ```
3. Run checks and tests:
   ```bash
   make vet               # Go static analysis (go vet)
   make test              # Fast unit tests with race detector (in-memory fakes)
   make coverage          # Filtered Go statement coverage (coverage/index.html & coverage/coverage.out)
   make test-integration  # Integration tests against Postgres + NATS
   ```
4. Regenerate contracts / SQL:
   ```bash
   make gen-proto
   make gen-sqlc
   ```
5. Build the slim non-root OCI container:
   ```bash
   make build-image
   ```

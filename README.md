# `rivendell-forge-identity` (Go — Slice 1)

Authentication, Ed25519 JWT/JWKS issuance, revocable refresh tokens, RBAC role management, and identity lifecycle events for **The Forge of Rivendell**.

- **Specification:** [Spec 001](../rivendell-forge-docs/specs/001-identity-service.md)
- **OpenAPI Contract:** [identity-v1.yaml](../rivendell-forge-docs/openapi/identity-v1.yaml)
- **Bruno Collection:** [bruno/identity-v1](../rivendell-forge-docs/bruno/README.md)
- **Protobuf Events:** [events.proto](../rivendell-forge-docs/proto/forge/identity/v1/events.proto)
- **Architecture:** Pragmatic Hexagonal Architecture + `UnitOfWork` ([ADR 0005](../rivendell-forge-docs/docs/adr/0005-service-internal-architecture.md), [ADR 0006](../rivendell-forge-docs/docs/adr/0006-go-service-stack-and-testing.md))

## Microservice Flow

```mermaid
flowchart LR
    Client["Client / Downstream Services"] -->|"REST/JSON (port 8081)"| HTTP["HTTP Adapter\n(stdlib net/http + slog)"]
    HTTP -->|"GET /.well-known/jwks.json"| Crypto["Crypto Adapter\n(Argon2id + Ed25519 JWT/JWKS)"]
    HTTP -->|"Bearer JWT + RBAC"| AuthSvc["App: AuthService\n(Login, Refresh Rotation, Logout, Me)"]
    HTTP -->|"Bearer JWT (steward)"| IdSvc["App: IdentityService\n(Bootstrap, Create, Roles, Deactivate)"]

    AuthSvc --> Domain["Domain Core\n(Entities, Roles, Invariants)"]
    IdSvc --> Domain

    AuthSvc --> Crypto
    IdSvc --> Crypto

    AuthSvc -->|"WithinTx"| UoW["UnitOfWork Port\n(pgx.Tx)"]
    IdSvc -->|"WithinTx"| UoW

    UoW --> PG["Postgres Adapter\n(pgx/v5 + sqlc + goose)"]
    PG --> DB[("PostgreSQL\nschema: identity")]

    IdSvc -->|"Domain Events"| NatsAd["NATS Adapter\n(Protobuf via Buf)"]
    NatsAd -->|"forge.identity.v1.*"| NATS["NATS JetStream\n(Stream: FORGE_IDENTITY)"]
    NATS -.->|"Async Consumption"| Smiths["Downstream Services\n(e.g., Smiths in Rust)"]
```

## Local Development

1. Start shared Postgres + NATS JetStream from `rivendell-forge-docs/infra/`:
   ```bash
   podman-compose -f ../rivendell-forge-docs/infra/compose.yml up -d
   ```
2. Run the service natively:
   ```bash
   BOOTSTRAP_STEWARD_EMAIL=elrond@rivendell.elf \
   BOOTSTRAP_STEWARD_PASSWORD=mithril-steward-secret \
   go run ./cmd/identity
   ```
3. Run tests:
   ```bash
   make test              # Fast unit tests (in-memory fakes)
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

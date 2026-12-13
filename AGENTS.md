# `rivendell-forge-identity` Agent Guidelines

Follow the shared engineering playbook and accepted ADRs in `../rivendell-forge-docs/`:
- Playbook: `../rivendell-forge-docs/AGENTS.md`
- Slice Spec: `../rivendell-forge-docs/specs/001-identity-service.md`
- OpenAPI Contract: `../rivendell-forge-docs/openapi/identity-v1.yaml`
- Protobuf Contracts: `../rivendell-forge-docs/proto/forge/identity/v1/events.proto`
- ADRs: `../rivendell-forge-docs/docs/adr/` (especially ADR 0003, ADR 0005, ADR 0006)

## Local Rules

- Keep `internal/domain` and `internal/app` free of HTTP, `pgx`, `nats`, and generated Protobuf imports.
- Never edit generated files under `internal/gen/proto/` or `internal/adapter/postgres/sqlcgen/` by hand—regenerate via `make gen-proto` / `make gen-sqlc`.
- Never log plaintext passwords, Argon2id hashes, private signing keys, or raw refresh tokens.

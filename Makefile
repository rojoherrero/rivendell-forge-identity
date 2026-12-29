PROTO_SRC := ../rivendell-forge-docs/proto
BADGE_SCRIPT := ../rivendell-forge-docs/scripts/update-coverage-badge.sh
GO_COVER_HTML := ../rivendell-forge-docs/scripts/go-cover-html
TEST_INFRA := ../rivendell-forge-docs/infra/run-with-test-infra.sh
TEST_DATABASE_URL ?= postgres://identity_user:identity_dev_pass@127.0.0.1:5433/rivendell_forge?sslmode=disable
TEST_NATS_URL ?= nats://127.0.0.1:4223
LOCAL_SECRETS_DIR ?= ../rivendell-forge-docs/infra/.local-secrets
LOCAL_DATABASE_PASSWORD ?= identity_dev_pass
LOCAL_BOOTSTRAP_STEWARD_EMAIL ?= elrond@rivendell.elf
LOCAL_BOOTSTRAP_STEWARD_PASSWORD ?= mithril-steward-secret
LOCAL_JWT_SIGNING_PRIVATE_KEY_FILE ?= $(LOCAL_SECRETS_DIR)/jwt_signing_private_key

.PHONY: gen-proto gen-sqlc vet test test-integration coverage build-image run-local

gen-proto:
	podman run --rm --network=host \
		-v "$(CURDIR):/service:Z" \
		-v "$(abspath $(PROTO_SRC)):/proto:ro,Z" \
		-w /service \
		docker.io/bufbuild/buf:latest generate /proto

gen-sqlc:
	podman run --rm \
		-v "$(CURDIR):/service:Z" \
		-w /service \
		docker.io/sqlc/sqlc:latest generate

vet:
	go vet ./...

test:
	go test -race ./...

test-integration:
	DATABASE_URL="$(TEST_DATABASE_URL)" NATS_URL="$(TEST_NATS_URL)" $(TEST_INFRA) go test -race -count=1 -tags=integration ./...

coverage:
	@mkdir -p coverage
	go test -race -coverpkg=./internal/...,./cmd/... -coverprofile=coverage/raw.out ./...
	@awk 'NR == 1 || ($$0 !~ /\/sqlcgen\// && $$0 !~ /\/internal\/gen\//)' coverage/raw.out > coverage/coverage.out
	@rm -f coverage/raw.out
	@go tool cover -func=coverage/coverage.out
	@test -d $(GO_COVER_HTML) && go -C $(GO_COVER_HTML) run . -in "$(CURDIR)/coverage/coverage.out" -out "$(CURDIR)/coverage" -root "$(CURDIR)" || go tool cover -html=coverage/coverage.out -o coverage/index.html
	@test -x $(BADGE_SCRIPT) && $(BADGE_SCRIPT) README.md --from-go coverage/coverage.out || true
	@echo ""
	@echo "Coverage reports written to coverage/index.html and coverage/coverage.out"

build-image:
	podman build --network=host -t rivendell-forge-identity:local -f Containerfile .

run-local:
	@if [ ! -s "$(LOCAL_JWT_SIGNING_PRIVATE_KEY_FILE)" ]; then \
		echo "Error: missing or empty JWT signing key at $(LOCAL_JWT_SIGNING_PRIVATE_KEY_FILE)." >&2; \
		echo "Hint: run '../rivendell-forge-docs/infra/up.sh --deps-only' first to start local Postgres/NATS and generate infra/.local-secrets/." >&2; \
		exit 1; \
	fi
	DATABASE_PASSWORD="$(LOCAL_DATABASE_PASSWORD)" \
	BOOTSTRAP_STEWARD_EMAIL="$(LOCAL_BOOTSTRAP_STEWARD_EMAIL)" \
	BOOTSTRAP_STEWARD_PASSWORD="$(LOCAL_BOOTSTRAP_STEWARD_PASSWORD)" \
	JWT_SIGNING_PRIVATE_KEY_FILE="$(LOCAL_JWT_SIGNING_PRIVATE_KEY_FILE)" \
	go run ./cmd/identity

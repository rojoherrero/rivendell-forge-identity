PROTO_SRC := ../rivendell-forge-docs/proto
BADGE_SCRIPT := ../rivendell-forge-docs/scripts/update-coverage-badge.sh
GO_COVER_HTML := ../rivendell-forge-docs/scripts/go-cover-html
TEST_INFRA := ../rivendell-forge-docs/infra/run-with-test-infra.sh
TEST_DATABASE_URL ?= postgres://identity_user:identity_dev_pass@127.0.0.1:5433/rivendell_forge?sslmode=disable
TEST_NATS_URL ?= nats://127.0.0.1:4223

.PHONY: gen-proto gen-sqlc vet test test-integration coverage build-image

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

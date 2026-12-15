PROTO_SRC := ../rivendell-forge-docs/proto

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
	go test -race -tags=integration ./...

coverage:
	@mkdir -p coverage
	go test -race -coverpkg=./internal/...,./cmd/... -coverprofile=coverage/raw.out ./...
	@awk 'NR == 1 || ($$0 !~ /\/sqlcgen\// && $$0 !~ /\/internal\/gen\//)' coverage/raw.out > coverage/coverage.out
	@rm -f coverage/raw.out
	@go tool cover -func=coverage/coverage.out
	@go tool cover -html=coverage/coverage.out -o coverage/index.html
	@echo ""
	@echo "Coverage reports written to coverage/index.html and coverage/coverage.out"

build-image:
	podman build --network=host -t rivendell-forge-identity:local -f Containerfile .

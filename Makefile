PROTO_SRC := ../rivendell-forge-docs/proto

.PHONY: gen-proto gen-sqlc test test-integration build-image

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

test:
	go test -race ./...

test-integration:
	go test -race -tags=integration ./...

build-image:
	podman build --network=host -t rivendell-forge-identity:local -f Containerfile .

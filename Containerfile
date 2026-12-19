# syntax=docker/dockerfile:1

FROM docker.io/library/golang:1.27-alpine AS builder

WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download

COPY . .
RUN CGO_ENABLED=0 GOOS=linux GOARCH=amd64 \
    go build -trimpath -ldflags="-s -w" -o /out/identity ./cmd/identity

FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=builder /out/identity /identity
COPY --from=builder /src/config/default.yaml /etc/forge/default.yaml

EXPOSE 8081
USER nonroot:nonroot

ENTRYPOINT ["/identity"]

package config_test

import (
	"strings"
	"testing"

	"github.com/rojoherrero/rivendell-forge-identity/internal/config"
)

func TestValidationBoundsAndFailFastRules(t *testing.T) {
	defaultContent := readRepoDefault(t)

	cases := []struct {
		name    string
		overlay string
		env     map[string]string
		wantErr string
	}{
		// Server
		{"out of range server port", "", map[string]string{"PORT": "70000", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "server.port"},
		{"negative server read_timeout", "server:\n  read_timeout: -1s\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "server.read_timeout"},

		// Database
		{"zero max_connections", "", map[string]string{"DATABASE_MAX_CONNECTIONS": "0", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "database.max_connections"},
		{"unparseable DATABASE_URL", "", map[string]string{"DATABASE_URL": "://bad-uri", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "invalid DATABASE_URL"},
		{"invalid DATABASE_URL scheme", "", map[string]string{"DATABASE_URL": "mysql://u:p@localhost:3306/db", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "DATABASE_URL"},
		{"empty database.host", "database:\n  host: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "database.host"},
		{"invalid database.port", "database:\n  port: 0\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "database.port"},
		{"empty database.name", "database:\n  name: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "database.name"},
		{"empty database.user", "database:\n  user: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "database.user"},
		{"invalid database.ssl_mode", "", map[string]string{"DATABASE_SSL_MODE": "bogus", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "database.ssl_mode"},
		{"missing DB password", "", map[string]string{"ALLOW_EPHEMERAL_JWT_KEY": "true"}, "database password is required"},

		// NATS
		{"empty nats.url", "nats:\n  url: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "nats.url"},
		{"empty nats.stream_name", "nats:\n  stream_name: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "nats.stream_name"},

		// Outbox
		{"zero outbox poll_interval", "outbox:\n  poll_interval: 0s\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "outbox.poll_interval"},
		{"zero outbox batch_size", "outbox:\n  batch_size: 0\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "outbox.batch_size"},
		{"zero outbox publish_timeout", "outbox:\n  publish_timeout: 0s\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "outbox.publish_timeout"},
		{"zero outbox base_backoff", "outbox:\n  base_backoff: 0s\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "outbox.base_backoff"},
		{"zero outbox max_backoff", "outbox:\n  max_backoff: 0s\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "outbox.max_backoff"},
		{"outbox base_backoff exceeds max_backoff", "outbox:\n  base_backoff: 60s\n  max_backoff: 10s\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "must not exceed"},

		// Auth
		{"empty auth.issuer", "auth:\n  issuer: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "auth.issuer"},
		{"empty auth.audience", "auth:\n  audience: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "auth.audience"},
		{"empty auth.key_id", "auth:\n  key_id: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "auth.key_id"},
		{"zero access_token_ttl", "auth:\n  access_token_ttl: 0s\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "auth.access_token_ttl"},
		{"zero refresh_token_ttl", "auth:\n  refresh_token_ttl: 0s\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "auth.refresh_token_ttl"},
		{"missing JWT key without ephemeral opt-in", "", map[string]string{"DATABASE_PASSWORD": "s"}, "JWT signing key is required"},

		// Logging & Bootstrap
		{"invalid logging.level", "", map[string]string{"LOG_LEVEL": "verbose", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "logging.level"},

		// Observability
		{"empty observability.service_name", "observability:\n  service_name: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "observability.service_name"},
		{"invalid observability.sampler", "", map[string]string{"OTEL_TRACES_SAMPLER": "random_sampler", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "observability.sampler"},
		{"observability.sampler_arg below 0", "", map[string]string{"OTEL_TRACES_SAMPLER_ARG": "-0.1", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "observability.sampler_arg"},
		{"observability.sampler_arg above 1", "", map[string]string{"OTEL_TRACES_SAMPLER_ARG": "1.5", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "observability.sampler_arg"},
		{"observability.sampler_arg NaN", "", map[string]string{"OTEL_TRACES_SAMPLER_ARG": "NaN", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "observability.sampler_arg"},
		{"observability.sampler_arg Inf", "", map[string]string{"OTEL_TRACES_SAMPLER_ARG": "+Inf", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "observability.sampler_arg"},
		{"unparseable observability.otlp_endpoint", "", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "://bad-url", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "invalid observability.otlp_endpoint"},
		{"invalid observability.otlp_endpoint scheme", "", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "grpc://jaeger:4317", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "http:// or https://"},
		{"missing observability.otlp_endpoint host", "", map[string]string{"OTEL_EXPORTER_OTLP_ENDPOINT": "http:///v1/traces", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "http:// or https://"},

		{"bootstrap email without password", "", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true", "BOOTSTRAP_STEWARD_EMAIL": "elrond@rivendell.elf"}, "without a steward password"},
		{"bootstrap password without email", "", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true", "BOOTSTRAP_STEWARD_PASSWORD": "pw"}, "without bootstrap.steward_email"},
		{"bootstrap email+password with empty name", "bootstrap:\n  steward_email: a@b.com\n  steward_name: \"\"\n", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true", "BOOTSTRAP_STEWARD_PASSWORD": "pw"}, "bootstrap.steward_name"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"/etc/forge/default.yaml": defaultContent}
			env := make(map[string]string, len(tc.env)+1)
			for k, v := range tc.env {
				env[k] = v
			}
			if tc.overlay != "" {
				files["/etc/forge/overlay.yaml"] = tc.overlay
				env["CONFIG_FILE"] = "/etc/forge/overlay.yaml"
			}
			_, err := config.LoadWithOptions(config.Options{
				DefaultPaths: []string{"/etc/forge/default.yaml"},
				Getenv:       mapEnv(env),
				ReadFile:     memFiles(files),
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

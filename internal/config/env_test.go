package config_test

import (
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/rojoherrero/rivendell-forge-identity/internal/config"
)

func TestPrecedenceFourLayers(t *testing.T) {
	defaultContent := readRepoDefault(t)
	overlay := `
server:
  port: 8181
database:
  host: overlay-db
  max_connections: 25
nats:
  url: nats://overlay:4222
  stream_name: OVERLAY_STREAM
logging:
  dir: /overlay/logs
  level: warn
observability:
  service_name: overlay-identity
  otlp_endpoint: http://overlay-jaeger:4318
  sampler: always_off
  sampler_arg: 0.25
`
	files := map[string]string{
		"/etc/forge/default.yaml": defaultContent,
		"/etc/forge/overlay.yaml": overlay,
		"/secrets/db_pass":        "from-file-db-pass\n",
		"/secrets/jwt_key":        "from-file-jwt-key\n",
		"/secrets/steward_pass":   "from-file-steward-pass\n",
	}
	env := map[string]string{
		"CONFIG_FILE":                     "/etc/forge/overlay.yaml",
		"PORT":                            "9090",
		"DATABASE_HOST":                   "env-db",
		"DATABASE_PORT":                   "5433",
		"DATABASE_NAME":                   "env_forge",
		"DATABASE_USER":                   "env_user",
		"DATABASE_SSL_MODE":               "require",
		"DATABASE_MAX_CONNECTIONS":        "40",
		"DATABASE_PASSWORD":               "from-env-db-pass",
		"DATABASE_PASSWORD_FILE":          "/secrets/db_pass",
		"NATS_URL":                        "nats://env:4222",
		"NATS_STREAM_NAME":                "ENV_STREAM",
		"JWT_ISSUER":                      "custom-issuer",
		"JWT_AUDIENCE":                    "custom-aud",
		"JWT_KEY_ID":                      "custom-kid",
		"JWT_SIGNING_PRIVATE_KEY":         "from-env-jwt-key",
		"JWT_SIGNING_PRIVATE_KEY_FILE":    "/secrets/jwt_key",
		"ACCESS_TOKEN_TTL":                "5m",
		"REFRESH_TOKEN_TTL":               "24h",
		"LOG_DIR":                         "/env/logs",
		"LOG_LEVEL":                       "debug",
		"OTEL_SERVICE_NAME":               "env-identity",
		"OTEL_EXPORTER_OTLP_ENDPOINT":     "http://jaeger:4318",
		"OTEL_TRACES_SAMPLER":             "parentbased_traceidratio",
		"OTEL_TRACES_SAMPLER_ARG":         "0.5",
		"BOOTSTRAP_STEWARD_EMAIL":         "galadriel@rivendell.elf",
		"BOOTSTRAP_STEWARD_NAME":          "Galadriel",
		"BOOTSTRAP_STEWARD_PASSWORD":      "from-env-steward-pass",
		"BOOTSTRAP_STEWARD_PASSWORD_FILE": "/secrets/steward_pass",
	}

	cfg, err := config.LoadWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv:       mapEnv(env),
		ReadFile:     memFiles(files),
	})
	if err != nil {
		t.Fatalf("LoadWithOptions failed: %v", err)
	}

	if cfg.Server.Port != 9090 {
		t.Fatalf("expected env PORT 9090, got %d", cfg.Server.Port)
	}
	if cfg.Database.Host != "env-db" || cfg.Database.Port != 5433 || cfg.Database.Name != "env_forge" ||
		cfg.Database.User != "env_user" || cfg.Database.SSLMode != "require" || cfg.Database.MaxConnections != 40 {
		t.Fatalf("unexpected database overrides: %+v", cfg.Database)
	}
	u, _ := url.Parse(cfg.Database.URL)
	pw, _ := u.User.Password()
	if pw != "from-file-db-pass" {
		t.Fatalf("expected *_FILE to win over env DATABASE_PASSWORD, got %q", pw)
	}
	if cfg.Auth.JWTSigningPrivateKey != "from-file-jwt-key" || cfg.Bootstrap.StewardPassword != "from-file-steward-pass" {
		t.Fatalf("expected *_FILE secrets to win over env vars")
	}
	if cfg.NATS.URL != "nats://env:4222" || cfg.NATS.StreamName != "ENV_STREAM" {
		t.Fatalf("unexpected NATS overrides: %+v", cfg.NATS)
	}
	if cfg.Auth.Issuer != "custom-issuer" || cfg.Auth.Audience != "custom-aud" || cfg.Auth.KeyID != "custom-kid" ||
		cfg.Auth.AccessTokenTTL.Std() != 5*time.Minute || cfg.Auth.RefreshTokenTTL.Std() != 24*time.Hour {
		t.Fatalf("unexpected auth overrides: %+v", cfg.Auth)
	}
	lvl, err := cfg.Logging.SlogLevel()
	if err != nil || lvl != slog.LevelDebug || cfg.Logging.Dir != "/env/logs" {
		t.Fatalf("unexpected logging overrides: %+v (err=%v)", cfg.Logging, err)
	}
	if cfg.Observability.ServiceName != "env-identity" ||
		cfg.Observability.OTLPEndpoint != "http://jaeger:4318" ||
		cfg.Observability.Sampler != "parentbased_traceidratio" ||
		cfg.Observability.SamplerArg != 0.5 {
		t.Fatalf("unexpected observability overrides: %+v", cfg.Observability)
	}
}

func TestExplicitDatabaseURLWinsAndPreservesMaxConnections(t *testing.T) {
	defaultContent := readRepoDefault(t)
	files := map[string]string{
		"/etc/forge/default.yaml": defaultContent,
		"/secrets/db_pass":        "ignored-when-database-url-set",
	}
	env := map[string]string{
		"DATABASE_URL":            "postgres://test_u:test_p@127.0.0.1:5433/test_db?sslmode=disable",
		"DATABASE_PASSWORD_FILE":  "/secrets/db_pass",
		"ALLOW_EPHEMERAL_JWT_KEY": "true",
	}

	cfg, err := config.LoadWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv:       mapEnv(env),
		ReadFile:     memFiles(files),
	})
	if err != nil {
		t.Fatalf("LoadWithOptions failed: %v", err)
	}
	if cfg.Database.URL != env["DATABASE_URL"] {
		t.Fatalf("expected explicit DATABASE_URL to win, got %q", cfg.Database.URL)
	}
	if cfg.Database.MaxConnections != 10 {
		t.Fatalf("expected database.max_connections=10 preserved, got %d", cfg.Database.MaxConnections)
	}
	if !cfg.Auth.AllowEphemeralJWTKey {
		t.Fatal("expected AllowEphemeralJWTKey=true")
	}
}

func TestEnvAndSecretFileParseErrors(t *testing.T) {
	files := map[string]string{
		"/etc/forge/default.yaml": readRepoDefault(t),
		"/secrets/empty":          "  \n\t ",
	}

	cases := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{"invalid PORT", map[string]string{"PORT": "abc", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "invalid PORT"},
		{"invalid DATABASE_PORT", map[string]string{"DATABASE_PORT": "bad", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "invalid DATABASE_PORT"},
		{"invalid DATABASE_MAX_CONNECTIONS", map[string]string{"DATABASE_MAX_CONNECTIONS": "nope", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "invalid DATABASE_MAX_CONNECTIONS"},
		{"invalid ACCESS_TOKEN_TTL", map[string]string{"ACCESS_TOKEN_TTL": "invalid-dur", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "invalid ACCESS_TOKEN_TTL"},
		{"invalid REFRESH_TOKEN_TTL", map[string]string{"REFRESH_TOKEN_TTL": "7d", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "invalid REFRESH_TOKEN_TTL"},
		{"invalid ALLOW_EPHEMERAL_JWT_KEY", map[string]string{"ALLOW_EPHEMERAL_JWT_KEY": "maybe", "DATABASE_PASSWORD": "s"}, "invalid ALLOW_EPHEMERAL_JWT_KEY"},
		{"invalid OTEL_TRACES_SAMPLER_ARG", map[string]string{"OTEL_TRACES_SAMPLER_ARG": "not-a-float", "DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "invalid OTEL_TRACES_SAMPLER_ARG"},
		{"missing DATABASE_PASSWORD_FILE", map[string]string{"DATABASE_PASSWORD_FILE": "/secrets/missing", "ALLOW_EPHEMERAL_JWT_KEY": "true"}, "DATABASE_PASSWORD_FILE"},
		{"empty JWT_SIGNING_PRIVATE_KEY_FILE", map[string]string{"DATABASE_PASSWORD": "s", "JWT_SIGNING_PRIVATE_KEY_FILE": "/secrets/empty"}, "is empty"},
		{"empty BOOTSTRAP_STEWARD_PASSWORD_FILE", map[string]string{"DATABASE_PASSWORD": "s", "ALLOW_EPHEMERAL_JWT_KEY": "true", "BOOTSTRAP_STEWARD_PASSWORD_FILE": "/secrets/empty"}, "is empty"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := config.LoadWithOptions(config.Options{
				DefaultPaths: []string{"/etc/forge/default.yaml"},
				Getenv:       mapEnv(tc.env),
				ReadFile:     memFiles(files),
			})
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("expected error containing %q, got %v", tc.wantErr, err)
			}
		})
	}
}

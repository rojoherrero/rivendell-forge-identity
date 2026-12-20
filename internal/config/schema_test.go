package config_test

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"

	"github.com/rojoherrero/rivendell-forge-identity/internal/config"
	"gopkg.in/yaml.v3"
)

func TestDurationUnmarshalYAMLErrors(t *testing.T) {
	var d config.Duration
	if err := yaml.Unmarshal([]byte("[1, 2]"), &d); err == nil || !strings.Contains(err.Error(), "string scalar") {
		t.Fatalf("expected scalar error for sequence, got %v", err)
	}
	if err := yaml.Unmarshal([]byte(`""`), &d); err == nil || !strings.Contains(err.Error(), "must not be empty") {
		t.Fatalf("expected empty duration error, got %v", err)
	}
	if err := yaml.Unmarshal([]byte("not-a-duration"), &d); err == nil || !strings.Contains(err.Error(), "invalid duration") {
		t.Fatalf("expected invalid duration error, got %v", err)
	}
}

func TestLoggingConfigSlogLevel(t *testing.T) {
	cases := []struct {
		raw  string
		want slog.Level
	}{
		{"debug", slog.LevelDebug},
		{"INFO", slog.LevelInfo},
		{"warn", slog.LevelWarn},
		{"warning", slog.LevelWarn},
		{"error", slog.LevelError},
	}
	for _, tc := range cases {
		got, err := (config.LoggingConfig{Level: tc.raw}).SlogLevel()
		if err != nil || got != tc.want {
			t.Fatalf("SlogLevel(%q): got %v (err=%v), want %v", tc.raw, got, err, tc.want)
		}
	}
	if _, err := (config.LoggingConfig{Level: "trace"}).SlogLevel(); err == nil {
		t.Fatal("expected error for unknown log level")
	}
}

func TestConfigRedactsSecretsInStringAndSlog(t *testing.T) {
	files := map[string]string{
		"/etc/forge/default.yaml": readRepoDefault(t),
	}

	// With all secrets set
	cfg, err := config.LoadWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv: mapEnv(map[string]string{
			"DATABASE_PASSWORD":          "super-secret-db-pass",
			"JWT_SIGNING_PRIVATE_KEY":    "super-secret-jwt-key",
			"BOOTSTRAP_STEWARD_EMAIL":    "elrond@rivendell.elf",
			"BOOTSTRAP_STEWARD_PASSWORD": "super-secret-steward-pass",
		}),
		ReadFile: memFiles(files),
	})
	if err != nil {
		t.Fatalf("LoadWithOptions failed: %v", err)
	}

	var buf bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&buf, nil))
	logger.Info("loaded config", "config", cfg)

	combined := cfg.String() + "\n" + buf.String()
	for _, secret := range []string{"super-secret-db-pass", "super-secret-jwt-key", "super-secret-steward-pass"} {
		if strings.Contains(combined, secret) {
			t.Fatalf("secret %q leaked into output: %s", secret, combined)
		}
	}
	if !strings.Contains(combined, "[REDACTED]") {
		t.Fatalf("expected [REDACTED] markers in output: %s", combined)
	}
	if !strings.Contains(combined, `"service_name":"rivendell-forge-identity"`) ||
		!strings.Contains(combined, `"otlp_endpoint":"disabled"`) ||
		!strings.Contains(combined, `"sampler":"parentbased_always_on"`) {
		t.Fatalf("expected non-secret observability fields in startup log output: %s", buf.String())
	}

	// With explicit OTLP endpoint and optional secrets unset (ephemeral JWT key + no bootstrap steward)
	emptyOptCfg, err := config.LoadWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv: mapEnv(map[string]string{
			"DATABASE_PASSWORD":           "db-only-secret",
			"ALLOW_EPHEMERAL_JWT_KEY":     "true",
			"OTEL_EXPORTER_OTLP_ENDPOINT": "http://jaeger:4318",
		}),
		ReadFile: memFiles(files),
	})
	if err != nil {
		t.Fatalf("LoadWithOptions (ephemeral) failed: %v", err)
	}
	if strings.Contains(emptyOptCfg.String(), "db-only-secret") {
		t.Fatalf("DB password leaked into String(): %s", emptyOptCfg.String())
	}
	if !strings.Contains(emptyOptCfg.String(), "http://jaeger:4318") {
		t.Fatalf("expected OTLP endpoint in String(): %s", emptyOptCfg.String())
	}
}

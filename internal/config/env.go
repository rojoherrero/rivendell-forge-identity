package config

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type stringEnvBinding struct {
	key string
	dst *string
}

func applyEnvOverrides(cfg *Config, getenv func(string) string) error {
	stringBindings := []stringEnvBinding{
		{"DATABASE_URL", &cfg.Database.URL},
		{"DATABASE_HOST", &cfg.Database.Host},
		{"DATABASE_NAME", &cfg.Database.Name},
		{"DATABASE_USER", &cfg.Database.User},
		{"DATABASE_SSL_MODE", &cfg.Database.SSLMode},
		{"DATABASE_PASSWORD", &cfg.Database.password},
		{"NATS_URL", &cfg.NATS.URL},
		{"NATS_STREAM_NAME", &cfg.NATS.StreamName},
		{"JWT_ISSUER", &cfg.Auth.Issuer},
		{"JWT_AUDIENCE", &cfg.Auth.Audience},
		{"JWT_KEY_ID", &cfg.Auth.KeyID},
		{"JWT_SIGNING_PRIVATE_KEY", &cfg.Auth.JWTSigningPrivateKey},
		{"LOG_DIR", &cfg.Logging.Dir},
		{"LOG_LEVEL", &cfg.Logging.Level},
		{"OTEL_SERVICE_NAME", &cfg.Observability.ServiceName},
		{"OTEL_EXPORTER_OTLP_ENDPOINT", &cfg.Observability.OTLPEndpoint},
		{"OTEL_TRACES_SAMPLER", &cfg.Observability.Sampler},
		{"BOOTSTRAP_STEWARD_EMAIL", &cfg.Bootstrap.StewardEmail},
		{"BOOTSTRAP_STEWARD_NAME", &cfg.Bootstrap.StewardName},
		{"BOOTSTRAP_STEWARD_PASSWORD", &cfg.Bootstrap.StewardPassword},
	}
	for _, b := range stringBindings {
		if v := strings.TrimSpace(getenv(b.key)); v != "" {
			*b.dst = v
		}
	}

	checks := []error{
		overrideInt(getenv, "PORT", &cfg.Server.Port),
		overrideInt(getenv, "DATABASE_PORT", &cfg.Database.Port),
		overrideInt32(getenv, "DATABASE_MAX_CONNECTIONS", &cfg.Database.MaxConnections),
		overrideDuration(getenv, "ACCESS_TOKEN_TTL", &cfg.Auth.AccessTokenTTL),
		overrideDuration(getenv, "REFRESH_TOKEN_TTL", &cfg.Auth.RefreshTokenTTL),
		overrideBool(getenv, "ALLOW_EPHEMERAL_JWT_KEY", &cfg.Auth.AllowEphemeralJWTKey),
		overrideFloat64(getenv, "OTEL_TRACES_SAMPLER_ARG", &cfg.Observability.SamplerArg),
	}
	for _, err := range checks {
		if err != nil {
			return err
		}
	}
	return nil
}

func applySecretFiles(cfg *Config, opts Options) error {
	bindings := []stringEnvBinding{
		{"DATABASE_PASSWORD_FILE", &cfg.Database.password},
		{"JWT_SIGNING_PRIVATE_KEY_FILE", &cfg.Auth.JWTSigningPrivateKey},
		{"BOOTSTRAP_STEWARD_PASSWORD_FILE", &cfg.Bootstrap.StewardPassword},
	}
	for _, b := range bindings {
		path := strings.TrimSpace(opts.Getenv(b.key))
		if path == "" {
			continue
		}
		secret, err := readSecretFile(b.key, path, opts.ReadFile)
		if err != nil {
			return err
		}
		*b.dst = secret
	}
	return nil
}

func readSecretFile(envName, path string, readFile func(string) ([]byte, error)) (string, error) {
	raw, err := readFile(path)
	if err != nil {
		return "", fmt.Errorf("read %s (%q): %w", envName, path, err)
	}
	secret := strings.TrimSpace(string(raw))
	if secret == "" {
		return "", fmt.Errorf("%s (%q) is empty", envName, path)
	}
	return secret, nil
}

func overrideInt(getenv func(string) string, key string, dst *int) error {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return nil
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", key, raw, err)
	}
	*dst = v
	return nil
}

func overrideInt32(getenv func(string) string, key string, dst *int32) error {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", key, raw, err)
	}
	*dst = int32(v)
	return nil
}

func overrideDuration(getenv func(string) string, key string, dst *Duration) error {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", key, raw, err)
	}
	*dst = Duration(d)
	return nil
}

func overrideBool(getenv func(string) string, key string, dst *bool) error {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return nil
	}
	b, err := strconv.ParseBool(raw)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", key, raw, err)
	}
	*dst = b
	return nil
}

func overrideFloat64(getenv func(string) string, key string, dst *float64) error {
	raw := strings.TrimSpace(getenv(key))
	if raw == "" {
		return nil
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return fmt.Errorf("invalid %s %q: %w", key, raw, err)
	}
	*dst = v
	return nil
}

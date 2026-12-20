package config

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const redactedValue = "[REDACTED]"

// Duration wraps time.Duration for strict Go duration string decoding in YAML
// (e.g., "250ms", "5s", "15m", "168h").
type Duration time.Duration

// Std returns the underlying standard-library time.Duration.
func (d Duration) Std() time.Duration {
	return time.Duration(d)
}

// String formats the duration using time.Duration's representation.
func (d Duration) String() string {
	return time.Duration(d).String()
}

// UnmarshalYAML decodes a scalar duration string and rejects malformed values.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	if value.Kind != yaml.ScalarNode {
		return fmt.Errorf("duration must be a string scalar, got kind %d", value.Kind)
	}
	raw := strings.TrimSpace(value.Value)
	if raw == "" {
		return fmt.Errorf("duration must not be empty")
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	*d = Duration(parsed)
	return nil
}

// Config holds the complete resolved configuration for rivendell-forge-identity.
// Secret fields are intentionally excluded from YAML decoding so KnownFields(true)
// rejects accidental plaintext secrets in YAML files.
type Config struct {
	Server        ServerConfig        `yaml:"server"`
	Database      DatabaseConfig      `yaml:"database"`
	NATS          NATSConfig          `yaml:"nats"`
	Outbox        OutboxConfig        `yaml:"outbox"`
	Auth          AuthConfig          `yaml:"auth"`
	Logging       LoggingConfig       `yaml:"logging"`
	Observability ObservabilityConfig `yaml:"observability"`
	Bootstrap     BootstrapConfig     `yaml:"bootstrap"`
}

type ServerConfig struct {
	Port              int      `yaml:"port"`
	ReadHeaderTimeout Duration `yaml:"read_header_timeout"`
	ReadTimeout       Duration `yaml:"read_timeout"`
	WriteTimeout      Duration `yaml:"write_timeout"`
	IdleTimeout       Duration `yaml:"idle_timeout"`
	ShutdownTimeout   Duration `yaml:"shutdown_timeout"`
}

type DatabaseConfig struct {
	Host           string `yaml:"host"`
	Port           int    `yaml:"port"`
	Name           string `yaml:"name"`
	User           string `yaml:"user"`
	SSLMode        string `yaml:"ssl_mode"`
	MaxConnections int32  `yaml:"max_connections"`

	// URL is either supplied explicitly via DATABASE_URL or assembled from the
	// fields above plus DATABASE_PASSWORD[_FILE]. Never decoded from YAML.
	URL      string `yaml:"-"`
	password string
}

type NATSConfig struct {
	URL        string `yaml:"url"`
	StreamName string `yaml:"stream_name"`
}

type OutboxConfig struct {
	PollInterval   Duration `yaml:"poll_interval"`
	BatchSize      int32    `yaml:"batch_size"`
	PublishTimeout Duration `yaml:"publish_timeout"`
	BaseBackoff    Duration `yaml:"base_backoff"`
	MaxBackoff     Duration `yaml:"max_backoff"`
}

type AuthConfig struct {
	Issuer               string   `yaml:"issuer"`
	Audience             string   `yaml:"audience"`
	KeyID                string   `yaml:"key_id"`
	AccessTokenTTL       Duration `yaml:"access_token_ttl"`
	RefreshTokenTTL      Duration `yaml:"refresh_token_ttl"`
	AllowEphemeralJWTKey bool     `yaml:"allow_ephemeral_jwt_key"`

	// JWTSigningPrivateKey is loaded exclusively from env or *_FILE.
	JWTSigningPrivateKey string `yaml:"-"`
}

type LoggingConfig struct {
	Dir   string `yaml:"dir"`
	Level string `yaml:"level"`
}

type ObservabilityConfig struct {
	ServiceName  string  `yaml:"service_name"`
	OTLPEndpoint string  `yaml:"otlp_endpoint"`
	Sampler      string  `yaml:"sampler"`
	SamplerArg   float64 `yaml:"sampler_arg"`
}

// SlogLevel parses LoggingConfig.Level into a slog.Level.
func (l LoggingConfig) SlogLevel() (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(l.Level)) {
	case "debug":
		return slog.LevelDebug, nil
	case "info":
		return slog.LevelInfo, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid logging.level %q (expected debug, info, warn, or error)", l.Level)
	}
}

type BootstrapConfig struct {
	StewardEmail string `yaml:"steward_email"`
	StewardName  string `yaml:"steward_name"`

	// StewardPassword is loaded exclusively from env or *_FILE.
	StewardPassword string `yaml:"-"`
}

// LogValue implements slog.LogValuer with all secret fields redacted.
func (c Config) LogValue() slog.Value {
	return slog.GroupValue(
		slog.Group("server",
			slog.Int("port", c.Server.Port),
			slog.Duration("read_header_timeout", c.Server.ReadHeaderTimeout.Std()),
			slog.Duration("read_timeout", c.Server.ReadTimeout.Std()),
			slog.Duration("write_timeout", c.Server.WriteTimeout.Std()),
			slog.Duration("idle_timeout", c.Server.IdleTimeout.Std()),
			slog.Duration("shutdown_timeout", c.Server.ShutdownTimeout.Std()),
		),
		slog.Group("database",
			slog.String("host", c.Database.Host),
			slog.Int("port", c.Database.Port),
			slog.String("name", c.Database.Name),
			slog.String("user", c.Database.User),
			slog.String("ssl_mode", c.Database.SSLMode),
			slog.Int("max_connections", int(c.Database.MaxConnections)),
			slog.String("url", redactIfSet(c.Database.URL)),
		),
		slog.Group("nats",
			slog.String("url", c.NATS.URL),
			slog.String("stream_name", c.NATS.StreamName),
		),
		slog.Group("outbox",
			slog.Duration("poll_interval", c.Outbox.PollInterval.Std()),
			slog.Int("batch_size", int(c.Outbox.BatchSize)),
			slog.Duration("publish_timeout", c.Outbox.PublishTimeout.Std()),
			slog.Duration("base_backoff", c.Outbox.BaseBackoff.Std()),
			slog.Duration("max_backoff", c.Outbox.MaxBackoff.Std()),
		),
		slog.Group("auth",
			slog.String("issuer", c.Auth.Issuer),
			slog.String("audience", c.Auth.Audience),
			slog.String("key_id", c.Auth.KeyID),
			slog.Duration("access_token_ttl", c.Auth.AccessTokenTTL.Std()),
			slog.Duration("refresh_token_ttl", c.Auth.RefreshTokenTTL.Std()),
			slog.Bool("allow_ephemeral_jwt_key", c.Auth.AllowEphemeralJWTKey),
			slog.String("jwt_signing_private_key", redactIfSet(c.Auth.JWTSigningPrivateKey)),
		),
		slog.Group("logging",
			slog.String("dir", c.Logging.Dir),
			slog.String("level", c.Logging.Level),
		),
		slog.Group("observability",
			slog.String("service_name", c.Observability.ServiceName),
			slog.String("otlp_endpoint", formatOTLPEndpointForLog(c.Observability.OTLPEndpoint)),
			slog.String("sampler", c.Observability.Sampler),
			slog.Float64("sampler_arg", c.Observability.SamplerArg),
		),
		slog.Group("bootstrap",
			slog.String("steward_email", c.Bootstrap.StewardEmail),
			slog.String("steward_name", c.Bootstrap.StewardName),
			slog.String("steward_password", redactIfSet(c.Bootstrap.StewardPassword)),
		),
	)
}

// String implements fmt.Stringer with all secret fields redacted.
func (c Config) String() string {
	return fmt.Sprintf(
		"Config{server.port=%d db=%s:%d/%s?sslmode=%s(max_conns=%d,url=%s) nats=%s(%s) auth.kid=%s(key=%s,ephemeral=%t) log=%s(%s) obs=%s(otlp=%s,sampler=%s,arg=%g) bootstrap.email=%s(pass=%s)}",
		c.Server.Port,
		c.Database.Host, c.Database.Port, c.Database.Name, c.Database.SSLMode, c.Database.MaxConnections, redactIfSet(c.Database.URL),
		c.NATS.URL, c.NATS.StreamName,
		c.Auth.KeyID, redactIfSet(c.Auth.JWTSigningPrivateKey), c.Auth.AllowEphemeralJWTKey,
		c.Logging.Level, c.Logging.Dir,
		c.Observability.ServiceName, formatOTLPEndpointForLog(c.Observability.OTLPEndpoint), c.Observability.Sampler, c.Observability.SamplerArg,
		c.Bootstrap.StewardEmail, redactIfSet(c.Bootstrap.StewardPassword),
	)
}

func formatOTLPEndpointForLog(endpoint string) string {
	if strings.TrimSpace(endpoint) == "" {
		return "disabled"
	}
	return endpoint
}

func redactIfSet(v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	return redactedValue
}

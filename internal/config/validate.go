package config

import (
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var validSSLModes = map[string]struct{}{
	"disable":     {},
	"allow":       {},
	"prefer":      {},
	"require":     {},
	"verify-ca":   {},
	"verify-full": {},
}

var validOTelSamplers = map[string]struct{}{
	"always_on":                {},
	"always_off":               {},
	"traceidratio":             {},
	"parentbased_always_on":    {},
	"parentbased_always_off":   {},
	"parentbased_traceidratio": {},
}

func finalizeAndValidate(cfg *Config) error {
	if err := validateServer(cfg.Server); err != nil {
		return err
	}
	if err := finalizeAndValidateDatabase(&cfg.Database); err != nil {
		return err
	}
	if err := validateNATS(cfg.NATS); err != nil {
		return err
	}
	if err := validateOutbox(cfg.Outbox); err != nil {
		return err
	}
	if err := validateAuth(cfg.Auth); err != nil {
		return err
	}
	if _, err := cfg.Logging.SlogLevel(); err != nil {
		return err
	}
	if err := validateObservability(cfg.Observability); err != nil {
		return err
	}
	if err := validateBootstrap(cfg.Bootstrap); err != nil {
		return err
	}
	return nil
}

func validateServer(s ServerConfig) error {
	if err := validatePort("server.port", s.Port); err != nil {
		return err
	}
	checks := []struct {
		name string
		val  time.Duration
	}{
		{"server.read_header_timeout", s.ReadHeaderTimeout.Std()},
		{"server.read_timeout", s.ReadTimeout.Std()},
		{"server.write_timeout", s.WriteTimeout.Std()},
		{"server.idle_timeout", s.IdleTimeout.Std()},
		{"server.shutdown_timeout", s.ShutdownTimeout.Std()},
	}
	for _, c := range checks {
		if err := validatePositiveDuration(c.name, c.val); err != nil {
			return err
		}
	}
	return nil
}

func finalizeAndValidateDatabase(db *DatabaseConfig) error {
	if db.MaxConnections <= 0 {
		return fmt.Errorf("database.max_connections must be > 0, got %d", db.MaxConnections)
	}

	if strings.TrimSpace(db.URL) != "" {
		parsed, err := url.Parse(db.URL)
		if err != nil {
			return fmt.Errorf("invalid DATABASE_URL: %w", err)
		}
		if (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Host == "" {
			return errors.New("DATABASE_URL must be a valid postgres:// or postgresql:// URI with host")
		}
		return nil
	}

	if strings.TrimSpace(db.Host) == "" {
		return errors.New("database.host is required when DATABASE_URL is not set")
	}
	if err := validatePort("database.port", db.Port); err != nil {
		return err
	}
	if strings.TrimSpace(db.Name) == "" {
		return errors.New("database.name is required when DATABASE_URL is not set")
	}
	if strings.TrimSpace(db.User) == "" {
		return errors.New("database.user is required when DATABASE_URL is not set")
	}
	if _, ok := validSSLModes[db.SSLMode]; !ok {
		return fmt.Errorf("invalid database.ssl_mode %q", db.SSLMode)
	}
	if strings.TrimSpace(db.password) == "" {
		return errors.New("database password is required (set DATABASE_PASSWORD_FILE, DATABASE_PASSWORD, or DATABASE_URL)")
	}

	db.URL = buildPostgresURL(db.Host, db.Port, db.Name, db.User, db.password, db.SSLMode)
	return nil
}

func buildPostgresURL(host string, port int, name, user, password, sslMode string) string {
	q := url.Values{}
	q.Set("sslmode", sslMode)
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(user, password),
		Host:     net.JoinHostPort(host, strconv.Itoa(port)),
		Path:     "/" + name,
		RawQuery: q.Encode(),
	}
	return u.String()
}

func validateNATS(n NATSConfig) error {
	if strings.TrimSpace(n.URL) == "" {
		return errors.New("nats.url is required")
	}
	if strings.TrimSpace(n.StreamName) == "" {
		return errors.New("nats.stream_name is required")
	}
	return nil
}

func validateOutbox(o OutboxConfig) error {
	if err := validatePositiveDuration("outbox.poll_interval", o.PollInterval.Std()); err != nil {
		return err
	}
	if o.BatchSize <= 0 {
		return fmt.Errorf("outbox.batch_size must be > 0, got %d", o.BatchSize)
	}
	if err := validatePositiveDuration("outbox.publish_timeout", o.PublishTimeout.Std()); err != nil {
		return err
	}
	if err := validatePositiveDuration("outbox.base_backoff", o.BaseBackoff.Std()); err != nil {
		return err
	}
	if err := validatePositiveDuration("outbox.max_backoff", o.MaxBackoff.Std()); err != nil {
		return err
	}
	if o.BaseBackoff.Std() > o.MaxBackoff.Std() {
		return fmt.Errorf("outbox.base_backoff (%s) must not exceed outbox.max_backoff (%s)", o.BaseBackoff, o.MaxBackoff)
	}
	return nil
}

func validateAuth(a AuthConfig) error {
	if strings.TrimSpace(a.Issuer) == "" {
		return errors.New("auth.issuer is required")
	}
	if strings.TrimSpace(a.Audience) == "" {
		return errors.New("auth.audience is required")
	}
	if strings.TrimSpace(a.KeyID) == "" {
		return errors.New("auth.key_id is required")
	}
	if err := validatePositiveDuration("auth.access_token_ttl", a.AccessTokenTTL.Std()); err != nil {
		return err
	}
	if err := validatePositiveDuration("auth.refresh_token_ttl", a.RefreshTokenTTL.Std()); err != nil {
		return err
	}
	if strings.TrimSpace(a.JWTSigningPrivateKey) == "" && !a.AllowEphemeralJWTKey {
		return errors.New("JWT signing key is required (set JWT_SIGNING_PRIVATE_KEY_FILE, JWT_SIGNING_PRIVATE_KEY, or opt in with ALLOW_EPHEMERAL_JWT_KEY=true)")
	}
	return nil
}

func validateObservability(o ObservabilityConfig) error {
	if strings.TrimSpace(o.ServiceName) == "" {
		return errors.New("observability.service_name is required")
	}
	if _, ok := validOTelSamplers[o.Sampler]; !ok {
		return fmt.Errorf("invalid observability.sampler %q", o.Sampler)
	}
	if math.IsNaN(o.SamplerArg) || math.IsInf(o.SamplerArg, 0) || o.SamplerArg < 0.0 || o.SamplerArg > 1.0 {
		return fmt.Errorf("observability.sampler_arg must be between 0.0 and 1.0, got %v", o.SamplerArg)
	}
	if ep := strings.TrimSpace(o.OTLPEndpoint); ep != "" {
		parsed, err := url.Parse(ep)
		if err != nil {
			return fmt.Errorf("invalid observability.otlp_endpoint: %w", err)
		}
		if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return fmt.Errorf("observability.otlp_endpoint must be a valid http:// or https:// URL with host, got %q", ep)
		}
	}
	return nil
}

func validateBootstrap(b BootstrapConfig) error {
	hasEmail := strings.TrimSpace(b.StewardEmail) != ""
	hasPass := strings.TrimSpace(b.StewardPassword) != ""
	if hasEmail && !hasPass {
		return errors.New("bootstrap.steward_email is set without a steward password (set BOOTSTRAP_STEWARD_PASSWORD_FILE or BOOTSTRAP_STEWARD_PASSWORD)")
	}
	if hasPass && !hasEmail {
		return errors.New("bootstrap steward password is set without bootstrap.steward_email")
	}
	if hasEmail && strings.TrimSpace(b.StewardName) == "" {
		return errors.New("bootstrap.steward_name is required when bootstrap.steward_email is set")
	}
	return nil
}

func validatePort(name string, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%s must be between 1 and 65535, got %d", name, port)
	}
	return nil
}

func validatePositiveDuration(name string, d time.Duration) error {
	if d <= 0 {
		return fmt.Errorf("%s must be > 0, got %s", name, d)
	}
	return nil
}

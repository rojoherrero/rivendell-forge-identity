package config_test

import (
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/rojoherrero/rivendell-forge-identity/internal/config"
)

func TestLoadRepoDefaultYAMLAndComposeOverlay(t *testing.T) {
	defaultContent := readRepoDefault(t)
	overlay := `
server:
  port: 8081
database:
  host: postgres
  port: 5432
  name: rivendell_forge
  user: identity_user
  ssl_mode: disable
nats:
  url: nats://nats:4222
logging:
  dir: /var/log/forge
bootstrap:
  steward_email: elrond@rivendell.elf
  steward_name: Elrond
`
	files := map[string]string{
		"/etc/forge/default.yaml":            defaultContent,
		"/etc/forge/config.yaml":             overlay,
		"/run/secrets/db_password":           "p@ss:/?#% word!\n",
		"/run/secrets/jwt_key":               "  -----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----\n",
		"/run/secrets/bootstrap_steward_pwd": "mithril-steward-secret\n",
	}
	env := map[string]string{
		"CONFIG_FILE":                     "/etc/forge/config.yaml",
		"DATABASE_PASSWORD_FILE":          "/run/secrets/db_password",
		"JWT_SIGNING_PRIVATE_KEY_FILE":    "/run/secrets/jwt_key",
		"BOOTSTRAP_STEWARD_PASSWORD_FILE": "/run/secrets/bootstrap_steward_pwd",
	}

	cfg, err := config.LoadWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv:       mapEnv(env),
		ReadFile:     memFiles(files),
	})
	if err != nil {
		t.Fatalf("LoadWithOptions failed: %v", err)
	}

	if cfg.Server.Port != 8081 || cfg.Server.ShutdownTimeout.Std() != 10*time.Second {
		t.Fatalf("unexpected server config: %+v", cfg.Server)
	}
	if cfg.Database.Host != "postgres" || cfg.Database.MaxConnections != 10 {
		t.Fatalf("unexpected database config: %+v", cfg.Database)
	}
	parsedURL, err := url.Parse(cfg.Database.URL)
	if err != nil {
		t.Fatalf("parse assembled DATABASE_URL: %v", err)
	}
	gotPass, ok := parsedURL.User.Password()
	if !ok || gotPass != "p@ss:/?#% word!" {
		t.Fatalf("expected percent-encoded round-trip password, got %q (ok=%v)", gotPass, ok)
	}
	if cfg.NATS.URL != "nats://nats:4222" || cfg.NATS.StreamName != "FORGE_IDENTITY" {
		t.Fatalf("unexpected nats config: %+v", cfg.NATS)
	}
	if cfg.Outbox.PollInterval.Std() != 250*time.Millisecond || cfg.Outbox.BatchSize != 50 ||
		cfg.Outbox.PublishTimeout.Std() != 5*time.Second || cfg.Outbox.BaseBackoff.Std() != time.Second ||
		cfg.Outbox.MaxBackoff.Std() != 30*time.Second {
		t.Fatalf("unexpected outbox config: %+v", cfg.Outbox)
	}
	if cfg.Auth.Issuer != "rivendell-forge-identity" || cfg.Auth.Audience != "rivendell-forge" ||
		cfg.Auth.KeyID != "rivendell-identity-key-1" || cfg.Auth.AccessTokenTTL.Std() != 15*time.Minute ||
		cfg.Auth.RefreshTokenTTL.Std() != 168*time.Hour || cfg.Auth.AllowEphemeralJWTKey {
		t.Fatalf("unexpected auth config: %+v", cfg.Auth)
	}
	if cfg.Auth.JWTSigningPrivateKey != "-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----" {
		t.Fatalf("expected trimmed PEM key, got %q", cfg.Auth.JWTSigningPrivateKey)
	}
	if cfg.Logging.Dir != "/var/log/forge" || cfg.Logging.Level != "info" {
		t.Fatalf("unexpected logging config: %+v", cfg.Logging)
	}
	if cfg.Bootstrap.StewardEmail != "elrond@rivendell.elf" || cfg.Bootstrap.StewardName != "Elrond" || cfg.Bootstrap.StewardPassword != "mithril-steward-secret" {
		t.Fatalf("unexpected bootstrap config: %+v", cfg.Bootstrap)
	}
}

func TestStrictDiskLookupAndYAMLDecodingErrors(t *testing.T) {
	defaultContent := readRepoDefault(t)
	baseEnv := map[string]string{"DATABASE_PASSWORD": "p", "ALLOW_EPHEMERAL_JWT_KEY": "true"}

	if _, err := config.LoadWithOptions(config.Options{
		DefaultPaths: []string{"/nonexistent/default.yaml", "also-missing/default.yaml"},
		Getenv:       mapEnv(nil),
		ReadFile:     memFiles(nil),
	}); err == nil || !strings.Contains(err.Error(), "default config file not found") {
		t.Fatalf("expected missing default.yaml error, got %v", err)
	}

	if _, err := config.LoadWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv:       mapEnv(nil),
		ReadFile:     func(string) ([]byte, error) { return nil, errors.New("permission denied") },
	}); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("expected permission denied error, got %v", err)
	}

	files := map[string]string{
		"/etc/forge/default.yaml":        defaultContent,
		"/etc/forge/typo.yaml":           "server:\n  prot: 8081\n",
		"/etc/forge/secret-in-yaml.yaml": "database:\n  password: leaked\n",
		"/etc/forge/multi.yaml":          "server:\n  port: 8081\n---\nserver:\n  port: 9090\n",
		"/etc/forge/empty.yaml":          "   \n# comment only\n",
	}

	for _, tc := range []struct {
		overlay string
		wantErr string
	}{
		{"/etc/forge/typo.yaml", "prot"},
		{"/etc/forge/secret-in-yaml.yaml", "password"},
		{"/etc/forge/multi.yaml", "trailing YAML"},
		{"/etc/forge/missing.yaml", "CONFIG_FILE"},
	} {
		env := map[string]string{
			"CONFIG_FILE":             tc.overlay,
			"DATABASE_PASSWORD":       "p",
			"ALLOW_EPHEMERAL_JWT_KEY": "true",
		}
		if _, err := config.LoadWithOptions(config.Options{
			DefaultPaths: []string{"/etc/forge/default.yaml"},
			Getenv:       mapEnv(env),
			ReadFile:     memFiles(files),
		}); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Fatalf("overlay %s: expected error containing %q, got %v", tc.overlay, tc.wantErr, err)
		}
	}

	if _, err := config.LoadWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/empty.yaml"},
		Getenv:       mapEnv(baseEnv),
		ReadFile:     memFiles(files),
	}); err == nil {
		t.Fatal("expected error for empty default.yaml")
	}

	if _, err := config.LoadWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv:       mapEnv(map[string]string{"CONFIG_FILE": "/etc/forge/empty.yaml", "DATABASE_PASSWORD": "p", "ALLOW_EPHEMERAL_JWT_KEY": "true"}),
		ReadFile:     memFiles(files),
	}); err != nil {
		t.Fatalf("expected empty overlay to be allowed, got %v", err)
	}
}

func TestHealthcheckPortSkipsSecretsAndValidatesInput(t *testing.T) {
	defaultContent := readRepoDefault(t)
	files := map[string]string{
		"/etc/forge/default.yaml": defaultContent,
		"/etc/forge/overlay.yaml": "server:\n  port: 8888\n",
	}

	port, err := config.LoadHealthcheckPortWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv:       mapEnv(map[string]string{"CONFIG_FILE": "/etc/forge/overlay.yaml"}),
		ReadFile:     memFiles(files),
	})
	if err != nil || port != 8888 {
		t.Fatalf("expected overlay port 8888, got %d (err=%v)", port, err)
	}

	port, err = config.LoadHealthcheckPortWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv:       mapEnv(map[string]string{"CONFIG_FILE": "/etc/forge/overlay.yaml", "PORT": "9191"}),
		ReadFile:     memFiles(files),
	})
	if err != nil || port != 9191 {
		t.Fatalf("expected env PORT 9191, got %d (err=%v)", port, err)
	}

	if _, err := config.LoadHealthcheckPortWithOptions(config.Options{
		DefaultPaths: []string{"/missing/default.yaml"},
		Getenv:       mapEnv(nil),
		ReadFile:     memFiles(files),
	}); err == nil {
		t.Fatal("expected error when default.yaml is missing")
	}

	if _, err := config.LoadHealthcheckPortWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv:       mapEnv(map[string]string{"PORT": "not-a-port"}),
		ReadFile:     memFiles(files),
	}); err == nil {
		t.Fatal("expected error for non-numeric PORT")
	}

	if _, err := config.LoadHealthcheckPortWithOptions(config.Options{
		DefaultPaths: []string{"/etc/forge/default.yaml"},
		Getenv:       mapEnv(map[string]string{"PORT": "0"}),
		ReadFile:     memFiles(files),
	}); err == nil {
		t.Fatal("expected error for PORT=0")
	}
}

func TestLoadFromDiskRelativePath(t *testing.T) {
	tmp := t.TempDir()
	cfgDir := filepath.Join(tmp, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "default.yaml"), []byte(readRepoDefault(t)), 0o600); err != nil {
		t.Fatal(err)
	}

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}

	t.Setenv("DATABASE_PASSWORD", "local-pass")
	t.Setenv("ALLOW_EPHEMERAL_JWT_KEY", "true")

	cfg, err := config.Load()
	if err != nil {
		t.Fatalf("config.Load from local config/default.yaml failed: %v", err)
	}
	if cfg.Server.Port != 8081 {
		t.Fatalf("expected port 8081, got %d", cfg.Server.Port)
	}

	port, err := config.LoadHealthcheckPort()
	if err != nil || port != 8081 {
		t.Fatalf("LoadHealthcheckPort failed: port=%d err=%v", port, err)
	}
}

package main

import (
	"net/http"
	"os"
	"time"
)

type config struct {
	Port                  string
	DatabaseURL           string
	NatsURL               string
	LogDir                string
	JWTKeyID              string
	JWTSigningPrivateKey  string
	AccessTokenTTL        time.Duration
	RefreshTokenTTL       time.Duration
	BootstrapStewardEmail string
	BootstrapStewardName  string
	BootstrapStewardPass  string
}

func loadConfig() config {
	return config{
		Port:                  envOr("PORT", "8081"),
		DatabaseURL:           envOr("DATABASE_URL", "postgres://identity_user:identity_dev_pass@localhost:5432/rivendell_forge?sslmode=disable"),
		NatsURL:               envOr("NATS_URL", "nats://localhost:4222"),
		LogDir:                os.Getenv("LOG_DIR"),
		JWTKeyID:              envOr("JWT_KEY_ID", "rivendell-identity-key-1"),
		JWTSigningPrivateKey:  os.Getenv("JWT_SIGNING_PRIVATE_KEY"),
		AccessTokenTTL:        envDuration("ACCESS_TOKEN_TTL", 15*time.Minute),
		RefreshTokenTTL:       envDuration("REFRESH_TOKEN_TTL", 7*24*time.Hour),
		BootstrapStewardEmail: os.Getenv("BOOTSTRAP_STEWARD_EMAIL"),
		BootstrapStewardName:  envOr("BOOTSTRAP_STEWARD_NAME", "Elrond"),
		BootstrapStewardPass:  os.Getenv("BOOTSTRAP_STEWARD_PASSWORD"),
	}
}

func runHealthcheck(port string) int {
	return runHealthcheckURL("http://127.0.0.1:" + port + "/healthz")
}

func runHealthcheckURL(url string) int {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(url)
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		return fallback
	}
	return d
}

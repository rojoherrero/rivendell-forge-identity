package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLoadConfigDefaultsAndOverrides(t *testing.T) {
	t.Setenv("PORT", "")
	t.Setenv("ACCESS_TOKEN_TTL", "")
	t.Setenv("REFRESH_TOKEN_TTL", "invalid-dur")

	cfg := loadConfig()
	if cfg.Port != "8081" || cfg.AccessTokenTTL != 15*time.Minute || cfg.RefreshTokenTTL != 7*24*time.Hour {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}

	t.Setenv("PORT", "9090")
	t.Setenv("JWT_KEY_ID", "custom-key")
	t.Setenv("ACCESS_TOKEN_TTL", "5m")
	t.Setenv("REFRESH_TOKEN_TTL", "24h")
	t.Setenv("LOG_DIR", "/tmp/id-logs")

	cfg = loadConfig()
	if cfg.Port != "9090" || cfg.JWTKeyID != "custom-key" || cfg.AccessTokenTTL != 5*time.Minute || cfg.RefreshTokenTTL != 24*time.Hour || cfg.LogDir != "/tmp/id-logs" {
		t.Fatalf("unexpected overrides: %+v", cfg)
	}
}

func TestRunHealthcheckURL(t *testing.T) {
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()
	if code := runHealthcheckURL(okSrv.URL); code != 0 {
		t.Fatalf("expected 0 for 200 OK, got %d", code)
	}

	errSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer errSrv.Close()
	if code := runHealthcheckURL(errSrv.URL); code != 1 {
		t.Fatalf("expected 1 for 503, got %d", code)
	}

	// Unreachable port -> 1
	if code := runHealthcheck("1"); code != 1 {
		t.Fatalf("expected 1 for unreachable healthcheck, got %d", code)
	}
}

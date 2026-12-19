package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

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
	if code := runHealthcheck(1); code != 1 {
		t.Fatalf("expected 1 for unreachable healthcheck, got %d", code)
	}
}

func TestBuildPoolConfig(t *testing.T) {
	cfg, err := buildPoolConfig("postgres://user:pass@localhost:5432/rivendell_forge?sslmode=disable", 18)
	if err != nil {
		t.Fatalf("buildPoolConfig failed: %v", err)
	}
	if cfg.MaxConns != 18 {
		t.Fatalf("expected MaxConns=18, got %d", cfg.MaxConns)
	}

	// Explicit pool_max_conns in DSN takes precedence
	cfgWithQuery, err := buildPoolConfig("postgres://user:pass@localhost:5432/rivendell_forge?sslmode=disable&pool_max_conns=7", 18)
	if err != nil {
		t.Fatalf("buildPoolConfig with DSN query failed: %v", err)
	}
	if cfgWithQuery.MaxConns != 7 {
		t.Fatalf("expected DSN pool_max_conns=7 to win, got %d", cfgWithQuery.MaxConns)
	}

	if _, err := buildPoolConfig("://invalid-dsn", 10); err == nil {
		t.Fatal("expected error for invalid DSN")
	}
}

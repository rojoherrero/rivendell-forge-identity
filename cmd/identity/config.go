package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func runHealthcheck(port int) int {
	return runHealthcheckURL("http://127.0.0.1:" + strconv.Itoa(port) + "/healthz")
}

func runHealthcheckURL(targetURL string) int {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(targetURL)
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

// buildPoolConfig parses databaseURL into a pgxpool.Config and applies
// maxConnections unless pool_max_conns is already explicitly set in the DSN.
func buildPoolConfig(databaseURL string, maxConnections int32) (*pgxpool.Config, error) {
	poolCfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse postgres pool config: %w", err)
	}
	parsed, err := url.Parse(databaseURL)
	if err == nil && parsed.Query().Has("pool_max_conns") {
		return poolCfg, nil
	}
	if maxConnections > 0 {
		poolCfg.MaxConns = maxConnections
	}
	return poolCfg, nil
}

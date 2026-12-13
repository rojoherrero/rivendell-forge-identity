package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	natsgo "github.com/nats-io/nats.go"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/crypto"
	httpadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/http"
	natsadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/nats"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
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

func main() {
	healthcheck := flag.Bool("healthcheck", false, "run HTTP liveness check against local /healthz and exit")
	flag.Parse()

	cfg := loadConfig()
	if *healthcheck {
		os.Exit(runHealthcheck(cfg.Port))
	}

	var logOutput io.Writer = os.Stdout
	var logCloser io.Closer
	if cfg.LogDir != "" {
		fileWriter, err := newDailyFileWriter(cfg.LogDir, "identity")
		if err != nil {
			fmt.Fprintf(os.Stderr, "init daily file logger: %v\n", err)
			os.Exit(1)
		}
		logCloser = fileWriter
		logOutput = io.MultiWriter(os.Stdout, fileWriter)
	}
	if logCloser != nil {
		defer logCloser.Close()
	}

	logger := slog.New(slog.NewJSONHandler(logOutput, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	if err := run(ctx, cfg, logger); err != nil {
		logger.Error("service terminated with error", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config, logger *slog.Logger) error {
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("create postgres pool: %w", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		return fmt.Errorf("ping postgres: %w", err)
	}
	if err := postgres.RunMigrations(ctx, pool); err != nil {
		return fmt.Errorf("run migrations: %w", err)
	}
	logger.Info("postgres connected and migrations applied")

	nc, err := natsgo.Connect(cfg.NatsURL, natsgo.Name("rivendell-forge-identity"))
	if err != nil {
		return fmt.Errorf("connect nats: %w", err)
	}
	defer nc.Close()

	publisher, err := natsadapter.NewPublisher(ctx, nc)
	if err != nil {
		return fmt.Errorf("init nats jetstream publisher: %w", err)
	}
	logger.Info("nats jetstream connected", "stream", natsadapter.StreamName)

	var privKey ed25519.PrivateKey
	if cfg.JWTSigningPrivateKey != "" {
		privKey, err = crypto.ParseEd25519PrivateKey(cfg.JWTSigningPrivateKey)
		if err != nil {
			return fmt.Errorf("parse JWT_SIGNING_PRIVATE_KEY: %w", err)
		}
	} else {
		privKey, err = crypto.GenerateEd25519PrivateKey()
		if err != nil {
			return err
		}
		logger.Warn("JWT_SIGNING_PRIVATE_KEY not set; using ephemeral Ed25519 key (dev only)")
	}

	issuer, err := crypto.NewEd25519TokenIssuer(cfg.JWTKeyID, privKey, cfg.AccessTokenTTL)
	if err != nil {
		return fmt.Errorf("init token issuer: %w", err)
	}
	hasher := crypto.NewArgon2idHasher()

	outboxNotify := make(chan struct{}, 1)
	uow := postgres.NewUnitOfWork(pool, postgres.WithOutboxNotify(outboxNotify))
	identityRepo := postgres.NewIdentityRepo(pool)
	refreshTokenRepo := postgres.NewRefreshTokenRepo(pool)

	authSvc := app.NewAuthService(uow, identityRepo, refreshTokenRepo, hasher, issuer, app.SystemClock{}, cfg.RefreshTokenTTL)
	identitySvc := app.NewIdentityService(uow, identityRepo, hasher, app.SystemClock{})

	relayCtx, cancelRelay := context.WithCancel(context.Background())
	relayDone := make(chan struct{})
	relay := postgres.NewOutboxRelay(pool, publisher, logger, postgres.WithNotifyChannel(outboxNotify))
	go func() {
		defer close(relayDone)
		relay.Run(relayCtx)
	}()
	defer func() {
		cancelRelay()
		<-relayDone
	}()

	if cfg.BootstrapStewardEmail != "" && cfg.BootstrapStewardPass != "" {
		created, err := identitySvc.BootstrapSteward(ctx, cfg.BootstrapStewardEmail, cfg.BootstrapStewardName, cfg.BootstrapStewardPass)
		if err != nil {
			return fmt.Errorf("bootstrap initial steward: %w", err)
		}
		if created {
			logger.Info("seeded initial steward account", "email", cfg.BootstrapStewardEmail)
		}
	}

	readyCheck := func(checkCtx context.Context) error {
		if err := pool.Ping(checkCtx); err != nil {
			return fmt.Errorf("postgres ping: %w", err)
		}
		if !nc.IsConnected() {
			return errors.New("nats not connected")
		}
		return nil
	}

	httpSrv := httpadapter.NewServer(authSvc, identitySvc, readyCheck, logger)
	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           httpSrv.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "addr", srv.Addr)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutting down http server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

func runHealthcheck(port string) int {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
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

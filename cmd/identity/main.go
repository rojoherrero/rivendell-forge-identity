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
	"strconv"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	natsgo "github.com/nats-io/nats.go"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/crypto"
	httpadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/http"
	natsadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/nats"
	"github.com/rojoherrero/rivendell-forge-identity/internal/adapter/postgres"
	"github.com/rojoherrero/rivendell-forge-identity/internal/app"
	"github.com/rojoherrero/rivendell-forge-identity/internal/config"
	"github.com/rojoherrero/rivendell-forge-identity/internal/observability"
)

func main() {
	healthcheck := flag.Bool("healthcheck", false, "run HTTP liveness check against local /healthz and exit")
	flag.Parse()

	if *healthcheck {
		port, err := config.LoadHealthcheckPort()
		if err != nil {
			fmt.Fprintf(os.Stderr, "load healthcheck port: %v\n", err)
			os.Exit(1)
		}
		os.Exit(runHealthcheck(port))
	}

	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "load config: %v\n", err)
		os.Exit(1)
	}

	logLevel, err := cfg.Logging.SlogLevel()
	if err != nil {
		fmt.Fprintf(os.Stderr, "parse log level: %v\n", err)
		os.Exit(1)
	}

	var logOutput io.Writer = os.Stdout
	var logCloser io.Closer
	if cfg.Logging.Dir != "" {
		fileWriter, err := newDailyFileWriter(cfg.Logging.Dir, "identity")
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

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	shutdownTracer, err := observability.InitTracing(ctx, cfg.Observability)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init tracing: %v\n", err)
		os.Exit(1)
	}
	otelLogHandler, shutdownLogger, err := observability.InitLogging(ctx, cfg.Observability, logLevel)
	if err != nil {
		fmt.Fprintf(os.Stderr, "init OTLP logging: %v\n", err)
		os.Exit(1)
	}

	localHandler := observability.NewTraceLogHandler(
		slog.NewJSONHandler(logOutput, &slog.HandlerOptions{Level: logLevel}),
	)
	logger := slog.New(observability.NewMultiHandler(localHandler, otelLogHandler))
	slog.SetDefault(logger)
	logger.Info("configuration loaded", "config", cfg)

	runErr := run(ctx, cfg, logger)
	if runErr != nil {
		logger.Error("service terminated with error", "error", runErr)
	}

	flushCtx, cancelFlush := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout.Std())
	defer cancelFlush()
	if err := shutdownTracer(flushCtx); err != nil {
		fmt.Fprintf(os.Stderr, "shutdown tracer provider: %v\n", err)
	}
	if err := shutdownLogger(flushCtx); err != nil {
		fmt.Fprintf(os.Stderr, "shutdown logger provider: %v\n", err)
	}

	if runErr != nil {
		if logCloser != nil {
			_ = logCloser.Close()
		}
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config.Config, logger *slog.Logger) error {
	poolCfg, err := buildPoolConfig(cfg.Database.URL, cfg.Database.MaxConnections)
	if err != nil {
		return err
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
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
	logger.Info("postgres connected and migrations applied", "max_connections", poolCfg.MaxConns)

	nc, err := natsgo.Connect(cfg.NATS.URL, natsgo.Name("rivendell-forge-identity"))
	if err != nil {
		return fmt.Errorf("connect nats: %w", err)
	}
	defer nc.Close()

	publisher, err := natsadapter.NewPublisherWithStream(ctx, nc, cfg.NATS.StreamName)
	if err != nil {
		return fmt.Errorf("init nats jetstream publisher: %w", err)
	}
	logger.Info("nats jetstream connected", "stream", cfg.NATS.StreamName)

	var privKey ed25519.PrivateKey
	if cfg.Auth.JWTSigningPrivateKey != "" {
		privKey, err = crypto.ParseEd25519PrivateKey(cfg.Auth.JWTSigningPrivateKey)
		if err != nil {
			return fmt.Errorf("parse JWT signing private key: %w", err)
		}
	} else {
		privKey, err = crypto.GenerateEd25519PrivateKey()
		if err != nil {
			return err
		}
		logger.Warn("JWT signing key not set; using ephemeral Ed25519 key (ALLOW_EPHEMERAL_JWT_KEY=true)")
	}

	issuer, err := crypto.NewEd25519TokenIssuer(
		cfg.Auth.KeyID,
		privKey,
		cfg.Auth.AccessTokenTTL.Std(),
		crypto.WithIssuer(cfg.Auth.Issuer),
		crypto.WithAudience(cfg.Auth.Audience),
	)
	if err != nil {
		return fmt.Errorf("init token issuer: %w", err)
	}
	hasher := crypto.NewArgon2idHasher()

	outboxNotify := make(chan struct{}, 1)
	uow := postgres.NewUnitOfWork(pool, postgres.WithOutboxNotify(outboxNotify))
	identityRepo := postgres.NewIdentityRepo(pool)
	refreshTokenRepo := postgres.NewRefreshTokenRepo(pool)

	authSvc := app.NewAuthService(uow, identityRepo, refreshTokenRepo, hasher, issuer, app.SystemClock{}, cfg.Auth.RefreshTokenTTL.Std())
	identitySvc := app.NewIdentityService(uow, identityRepo, hasher, app.SystemClock{})

	relayCtx, cancelRelay := context.WithCancel(context.Background())
	relayDone := make(chan struct{})
	relay := postgres.NewOutboxRelay(
		pool,
		publisher,
		logger,
		postgres.WithNotifyChannel(outboxNotify),
		postgres.WithPollInterval(cfg.Outbox.PollInterval.Std()),
		postgres.WithBatchSize(cfg.Outbox.BatchSize),
		postgres.WithPublishTimeout(cfg.Outbox.PublishTimeout.Std()),
		postgres.WithBaseBackoff(cfg.Outbox.BaseBackoff.Std()),
		postgres.WithMaxBackoff(cfg.Outbox.MaxBackoff.Std()),
	)
	go func() {
		defer close(relayDone)
		relay.Run(relayCtx)
	}()
	defer func() {
		cancelRelay()
		<-relayDone
	}()

	if cfg.Bootstrap.StewardEmail != "" && cfg.Bootstrap.StewardPassword != "" {
		created, err := identitySvc.BootstrapSteward(ctx, cfg.Bootstrap.StewardEmail, cfg.Bootstrap.StewardName, cfg.Bootstrap.StewardPassword)
		if err != nil {
			return fmt.Errorf("bootstrap initial steward: %w", err)
		}
		if created {
			logger.Info("seeded initial steward account", "email", cfg.Bootstrap.StewardEmail)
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
		Addr:              ":" + strconv.Itoa(cfg.Server.Port),
		Handler:           httpSrv.Handler(),
		ReadHeaderTimeout: cfg.Server.ReadHeaderTimeout.Std(),
		ReadTimeout:       cfg.Server.ReadTimeout.Std(),
		WriteTimeout:      cfg.Server.WriteTimeout.Std(),
		IdleTimeout:       cfg.Server.IdleTimeout.Std(),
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
		shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.Server.ShutdownTimeout.Std())
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	case err := <-errCh:
		return err
	}
}

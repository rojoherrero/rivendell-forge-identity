package observability

import (
	"context"
	"fmt"
	"log/slog"
	"strings"

	"github.com/rojoherrero/rivendell-forge-identity/internal/config"
	"go.opentelemetry.io/contrib/bridges/otelslog"
	"go.opentelemetry.io/otel/exporters/otlp/otlplog/otlploghttp"
	sdklog "go.opentelemetry.io/otel/sdk/log"
)

// InitLogging configures an OTLP/HTTP Protobuf LoggerProvider and returns an
// slog.Handler backed by otelslog along with its shutdown function. When
// cfg.OTLPEndpoint is empty, it returns (nil, noopShutdown, nil) with zero
// background network activity.
func InitLogging(ctx context.Context, cfg config.ObservabilityConfig, minLevel slog.Leveler) (slog.Handler, func(context.Context) error, error) {
	if strings.TrimSpace(cfg.OTLPEndpoint) == "" {
		return nil, func(context.Context) error { return nil }, nil
	}

	logsURL, err := logsEndpointURL(cfg.OTLPEndpoint)
	if err != nil {
		return nil, nil, err
	}

	exporter, err := otlploghttp.New(ctx, otlploghttp.WithEndpointURL(logsURL))
	if err != nil {
		return nil, nil, fmt.Errorf("create OTLP HTTP log exporter: %w", err)
	}

	lp := sdklog.NewLoggerProvider(
		sdklog.WithProcessor(sdklog.NewBatchProcessor(exporter)),
		sdklog.WithResource(newServiceResource(cfg.ServiceName)),
	)

	var handler slog.Handler = otelslog.NewHandler(
		cfg.ServiceName,
		otelslog.WithLoggerProvider(lp),
	)
	if minLevel != nil {
		handler = &levelFilterHandler{next: handler, minLevel: minLevel}
	}
	return handler, lp.Shutdown, nil
}

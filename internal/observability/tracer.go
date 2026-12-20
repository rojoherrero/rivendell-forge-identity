package observability

import (
	"context"
	"fmt"
	"net/url"
	"strings"

	"github.com/rojoherrero/rivendell-forge-identity/internal/config"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// TracerName identifies the instrumentation scope for rivendell-forge-identity.
const TracerName = "github.com/rojoherrero/rivendell-forge-identity"

// InitTracing configures the global W3C propagator and OpenTelemetry tracer
// provider. When cfg.OTLPEndpoint is empty, a silent no-op provider is
// installed with zero background network activity.
func InitTracing(ctx context.Context, cfg config.ObservabilityConfig) (func(context.Context) error, error) {
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))

	if strings.TrimSpace(cfg.OTLPEndpoint) == "" {
		otel.SetTracerProvider(noop.NewTracerProvider())
		return func(context.Context) error { return nil }, nil
	}

	tracesURL, err := tracesEndpointURL(cfg.OTLPEndpoint)
	if err != nil {
		return nil, err
	}

	sampler, err := BuildSampler(cfg.Sampler, cfg.SamplerArg)
	if err != nil {
		return nil, err
	}

	exporter, err := otlptracehttp.New(ctx, otlptracehttp.WithEndpointURL(tracesURL))
	if err != nil {
		return nil, fmt.Errorf("create OTLP HTTP trace exporter: %w", err)
	}

	res := newServiceResource(cfg.ServiceName)

	tp := sdktrace.NewTracerProvider(
		sdktrace.WithBatcher(exporter),
		sdktrace.WithResource(res),
		sdktrace.WithSampler(sampler),
	)
	otel.SetTracerProvider(tp)
	return tp.Shutdown, nil
}

func newServiceResource(serviceName string) *resource.Resource {
	return resource.NewSchemaless(
		attribute.String("service.name", serviceName),
	)
}

// BuildSampler maps a standard OpenTelemetry sampler name and ratio argument to
// an sdktrace.Sampler implementation.
func BuildSampler(name string, arg float64) (sdktrace.Sampler, error) {
	switch name {
	case "always_on":
		return sdktrace.AlwaysSample(), nil
	case "always_off":
		return sdktrace.NeverSample(), nil
	case "traceidratio":
		return sdktrace.TraceIDRatioBased(arg), nil
	case "parentbased_always_on":
		return sdktrace.ParentBased(sdktrace.AlwaysSample()), nil
	case "parentbased_always_off":
		return sdktrace.ParentBased(sdktrace.NeverSample()), nil
	case "parentbased_traceidratio":
		return sdktrace.ParentBased(sdktrace.TraceIDRatioBased(arg)), nil
	default:
		return nil, fmt.Errorf("unsupported observability sampler %q", name)
	}
}

func tracesEndpointURL(baseEndpoint string) (string, error) {
	return otlpSignalEndpointURL(baseEndpoint, "/v1/traces")
}

func logsEndpointURL(baseEndpoint string) (string, error) {
	return otlpSignalEndpointURL(baseEndpoint, "/v1/logs")
}

func otlpSignalEndpointURL(baseEndpoint, signalPath string) (string, error) {
	raw := strings.TrimSpace(baseEndpoint)
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse OTLP endpoint %q: %w", raw, err)
	}
	if (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return "", fmt.Errorf("OTLP endpoint must be an http:// or https:// URL with host, got %q", raw)
	}
	trimmedPath := strings.TrimRight(parsed.Path, "/")
	if !strings.HasSuffix(trimmedPath, signalPath) {
		parsed.Path = trimmedPath + signalPath
	} else {
		parsed.Path = trimmedPath
	}
	return parsed.String(), nil
}

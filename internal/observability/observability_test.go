package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rojoherrero/rivendell-forge-identity/internal/config"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func TestInitTracingNoOpMode(t *testing.T) {
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	shutdown, err := InitTracing(context.Background(), config.ObservabilityConfig{
		ServiceName:  "rivendell-forge-identity",
		OTLPEndpoint: "",
		Sampler:      "parentbased_always_on",
		SamplerArg:   1.0,
	})
	if err != nil {
		t.Fatalf("InitTracing no-op failed: %v", err)
	}

	ctx, span := otel.Tracer(TracerName).Start(context.Background(), "noop-op")
	defer span.End()

	if trace.SpanContextFromContext(ctx).IsValid() {
		t.Fatal("expected invalid SpanContext in no-op mode")
	}

	// Propagator must still be registered even in no-op mode
	parentTP := "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01"
	extracted := ExtractTraceContext(context.Background(), parentTP, "congo=t61rcWkgMzE")
	sc := trace.SpanContextFromContext(extracted)
	if !sc.IsValid() || sc.TraceID().String() != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("expected W3C extraction to work in no-op mode, got %+v", sc)
	}

	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("no-op shutdown failed: %v", err)
	}
}

func TestInitTracingOTLPHTTPExportAndErrors(t *testing.T) {
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	var (
		mu          sync.Mutex
		gotPath     string
		gotCT       string
		gotBodySize int
	)
	collector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		gotPath = r.URL.Path
		gotCT = r.Header.Get("Content-Type")
		gotBodySize = len(body)
		mu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer collector.Close()

	shutdown, err := InitTracing(context.Background(), config.ObservabilityConfig{
		ServiceName:  "rivendell-forge-identity",
		OTLPEndpoint: collector.URL,
		Sampler:      "always_on",
		SamplerArg:   1.0,
	})
	if err != nil {
		t.Fatalf("InitTracing OTLP failed: %v", err)
	}

	_, span := otel.Tracer(TracerName).Start(context.Background(), "exported-op")
	span.End()

	flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := shutdown(flushCtx); err != nil {
		t.Fatalf("OTLP shutdown failed: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/v1/traces" {
		t.Fatalf("expected OTLP POST to /v1/traces, got %q", gotPath)
	}
	if !strings.Contains(gotCT, "application/x-protobuf") {
		t.Fatalf("expected protobuf content-type, got %q", gotCT)
	}
	if gotBodySize == 0 {
		t.Fatal("expected non-empty OTLP protobuf payload")
	}

	// Error paths: invalid endpoint and invalid sampler
	if _, err := InitTracing(context.Background(), config.ObservabilityConfig{
		ServiceName:  "rivendell-forge-identity",
		OTLPEndpoint: "grpc://jaeger:4317",
		Sampler:      "always_on",
	}); err == nil {
		t.Fatal("expected error for non-http OTLP endpoint")
	}
	if _, err := InitTracing(context.Background(), config.ObservabilityConfig{
		ServiceName:  "rivendell-forge-identity",
		OTLPEndpoint: "http://jaeger:4318",
		Sampler:      "unknown_sampler",
	}); err == nil {
		t.Fatal("expected error for unsupported sampler")
	}
}

func TestBuildSamplerAndEndpointNormalization(t *testing.T) {
	samplers := []string{
		"always_on",
		"always_off",
		"traceidratio",
		"parentbased_always_on",
		"parentbased_always_off",
		"parentbased_traceidratio",
	}
	for _, name := range samplers {
		s, err := BuildSampler(name, 0.5)
		if err != nil || s == nil {
			t.Fatalf("BuildSampler(%q) failed: s=%v err=%v", name, s, err)
		}
	}
	if _, err := BuildSampler("bogus", 1.0); err == nil {
		t.Fatal("expected error for bogus sampler")
	}

	cases := []struct {
		in   string
		want string
	}{
		{"http://jaeger:4318", "http://jaeger:4318/v1/traces"},
		{"http://jaeger:4318/", "http://jaeger:4318/v1/traces"},
		{"http://jaeger:4318/v1/traces", "http://jaeger:4318/v1/traces"},
		{"https://otel.example.com/collector/", "https://otel.example.com/collector/v1/traces"},
	}
	for _, tc := range cases {
		got, err := tracesEndpointURL(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("tracesEndpointURL(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}

	if _, err := tracesEndpointURL("://bad"); err == nil {
		t.Fatal("expected parse error for malformed URL")
	}
}

func TestPropagationRoundTripAndHeaderInjection(t *testing.T) {
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })
	otel.SetTracerProvider(tp)

	// Empty context captures empty strings and injects nothing
	emptyTP, emptyTS := CaptureTraceContext(context.Background())
	if emptyTP != "" || emptyTS != "" {
		t.Fatalf("expected empty trace headers, got tp=%q ts=%q", emptyTP, emptyTS)
	}
	injectedEmpty := map[string]string{}
	InjectTraceHeaders(context.Background(), func(k, v string) { injectedEmpty[k] = v })
	if len(injectedEmpty) != 0 {
		t.Fatalf("expected no headers injected for empty ctx, got %+v", injectedEmpty)
	}

	// Extract with empty strings returns unchanged ctx
	if ExtractTraceContext(context.Background(), "", "") == nil {
		t.Fatal("expected non-nil context")
	}

	// Active span with tracestate round-trips through capture -> extract -> child -> inject
	parentCtx := ExtractTraceContext(
		context.Background(),
		"00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01",
		"vendor=val",
	)
	childCtx, span := otel.Tracer(TracerName).Start(parentCtx, "child-op")
	defer span.End()

	gotTP, gotTS := CaptureTraceContext(childCtx)
	if !strings.HasPrefix(gotTP, "00-4bf92f3577b34da6a3ce929d0e0e4736-") || gotTS != "vendor=val" {
		t.Fatalf("unexpected captured trace context: tp=%q ts=%q", gotTP, gotTS)
	}

	headers := map[string]string{}
	InjectTraceHeaders(childCtx, func(k, v string) { headers[k] = v })
	if headers["traceparent"] != gotTP || headers["tracestate"] != "vendor=val" {
		t.Fatalf("unexpected injected headers: %+v", headers)
	}
}

func TestTraceLogHandlerEnrichment(t *testing.T) {
	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	var buf bytes.Buffer
	handler := NewTraceLogHandler(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	logger := slog.New(handler)

	// 1. Without span: trace_id and span_id must be omitted (never all-zeros)
	logger.InfoContext(context.Background(), "no span event", "key", "val")
	var noSpanRow map[string]any
	if err := json.Unmarshal(buf.Bytes(), &noSpanRow); err != nil {
		t.Fatalf("unmarshal no-span log: %v", err)
	}
	if _, exists := noSpanRow["trace_id"]; exists {
		t.Fatalf("expected trace_id to be omitted without span, got %+v", noSpanRow)
	}
	if _, exists := noSpanRow["span_id"]; exists {
		t.Fatalf("expected span_id to be omitted without span, got %+v", noSpanRow)
	}

	// 2. With valid span: top-level 32-char trace_id & 16-char span_id added
	buf.Reset()
	ctx, span := tp.Tracer(TracerName).Start(context.Background(), "traced-op")
	sc := span.SpanContext()
	logger.With("service", "identity").InfoContext(ctx, "with span event")
	span.End()

	var tracedRow map[string]any
	if err := json.Unmarshal(buf.Bytes(), &tracedRow); err != nil {
		t.Fatalf("unmarshal traced log: %v", err)
	}
	if tracedRow["trace_id"] != sc.TraceID().String() || len(tracedRow["trace_id"].(string)) != 32 {
		t.Fatalf("unexpected trace_id: got %v want %s", tracedRow["trace_id"], sc.TraceID().String())
	}
	if tracedRow["span_id"] != sc.SpanID().String() || len(tracedRow["span_id"].(string)) != 16 {
		t.Fatalf("unexpected span_id: got %v want %s", tracedRow["span_id"], sc.SpanID().String())
	}
	if tracedRow["service"] != "identity" {
		t.Fatalf("expected WithAttrs to preserve attributes, got %+v", tracedRow)
	}

	// 3. WithGroup & Enabled delegation
	grouped := handler.WithGroup("meta")
	if !grouped.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("expected grouped handler to be enabled for info level")
	}
}

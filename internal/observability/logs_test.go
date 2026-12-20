package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rojoherrero/rivendell-forge-identity/internal/config"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestLogsEndpointURLNormalization(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"http://aspire-dashboard:18890", "http://aspire-dashboard:18890/v1/logs"},
		{"http://aspire-dashboard:18890/", "http://aspire-dashboard:18890/v1/logs"},
		{"http://aspire-dashboard:18890/v1/logs", "http://aspire-dashboard:18890/v1/logs"},
		{"https://otel.example.com/collector/", "https://otel.example.com/collector/v1/logs"},
	}
	for _, tc := range cases {
		got, err := logsEndpointURL(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("logsEndpointURL(%q) = %q, %v; want %q", tc.in, got, err, tc.want)
		}
	}

	for _, bad := range []string{"://bad", "grpc://aspire-dashboard:18889", "http:///v1/logs"} {
		if _, err := logsEndpointURL(bad); err == nil {
			t.Fatalf("expected error for invalid logs endpoint %q", bad)
		}
	}
}

func TestInitLoggingNoOpMode(t *testing.T) {
	h, shutdown, err := InitLogging(context.Background(), config.ObservabilityConfig{
		ServiceName:  "rivendell-forge-identity",
		OTLPEndpoint: "",
	}, slog.LevelInfo)
	if err != nil {
		t.Fatalf("InitLogging no-op failed: %v", err)
	}
	if h != nil {
		t.Fatalf("expected nil handler in no-op mode, got %T", h)
	}
	if err := shutdown(context.Background()); err != nil {
		t.Fatalf("no-op log shutdown failed: %v", err)
	}
}

func TestInitLoggingOTLPHTTPExportAndTeeFanOut(t *testing.T) {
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

	otelHandler, shutdownLogs, err := InitLogging(context.Background(), config.ObservabilityConfig{
		ServiceName:  "rivendell-forge-identity",
		OTLPEndpoint: collector.URL,
	}, slog.LevelInfo)
	if err != nil {
		t.Fatalf("InitLogging OTLP failed: %v", err)
	}

	var localBuf bytes.Buffer
	localHandler := NewTraceLogHandler(slog.NewJSONHandler(&localBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	logger := slog.New(NewMultiHandler(localHandler, otelHandler)).With("component", "test").WithGroup("details")

	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	ctx, span := tp.Tracer(TracerName).Start(context.Background(), "tee-op")
	sc := span.SpanContext()
	// Debug is below LevelInfo -> filtered by both local and OTLP handlers
	logger.DebugContext(ctx, "ignored debug log")
	// Info is emitted to both local JSONL and OTLP
	logger.InfoContext(ctx, "hello aspire", "request_id", "req-tee-1")
	span.End()

	flushCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := shutdownLogs(flushCtx); err != nil {
		t.Fatalf("OTLP log shutdown failed: %v", err)
	}

	// Verify local JSONL output
	var row map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(localBuf.Bytes()), &row); err != nil {
		t.Fatalf("unmarshal local log: %v (raw=%q)", err, localBuf.String())
	}
	if row["msg"] != "hello aspire" || row["component"] != "test" {
		t.Fatalf("unexpected local log payload: %+v", row)
	}
	details, ok := row["details"].(map[string]any)
	if !ok || details["trace_id"] != sc.TraceID().String() || details["span_id"] != sc.SpanID().String() {
		t.Fatalf("expected trace_id/span_id in local log, got %+v", row)
	}

	// Verify OTLP/HTTP export hit /v1/logs with Protobuf
	mu.Lock()
	defer mu.Unlock()
	if gotPath != "/v1/logs" {
		t.Fatalf("expected OTLP log POST to /v1/logs, got %q", gotPath)
	}
	if !strings.Contains(gotCT, "application/x-protobuf") {
		t.Fatalf("expected protobuf content-type, got %q", gotCT)
	}
	if gotBodySize == 0 {
		t.Fatal("expected non-empty OTLP log protobuf payload")
	}

	// Error path: invalid endpoint
	if _, _, err := InitLogging(context.Background(), config.ObservabilityConfig{
		ServiceName:  "rivendell-forge-identity",
		OTLPEndpoint: "grpc://aspire-dashboard:18889",
	}, slog.LevelInfo); err == nil {
		t.Fatal("expected error for non-http OTLP logs endpoint")
	}
}

type failingLogHandler struct {
	err error
}

func (f failingLogHandler) Enabled(context.Context, slog.Level) bool { return true }
func (f failingLogHandler) Handle(context.Context, slog.Record) error {
	return f.err
}
func (f failingLogHandler) WithAttrs([]slog.Attr) slog.Handler { return f }
func (f failingLogHandler) WithGroup(string) slog.Handler      { return f }

func TestMultiHandlerFanOutAndLevelFilter(t *testing.T) {
	// Single non-nil handler unwraps directly
	var singleBuf bytes.Buffer
	single := slog.NewJSONHandler(&singleBuf, nil)
	if got := NewMultiHandler(nil, single, nil); got != single {
		t.Fatalf("expected single non-nil handler to unwrap directly, got %T", got)
	}

	// Empty MultiHandler is safely disabled
	empty := NewMultiHandler(nil)
	if empty.Enabled(context.Background(), slog.LevelError) {
		t.Fatal("expected empty MultiHandler to be disabled")
	}
	if err := empty.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelInfo, "noop", 0)); err != nil {
		t.Fatalf("expected nil error on empty MultiHandler.Handle, got %v", err)
	}

	// Fan-out across two handlers with different minimum levels
	var infoBuf, warnBuf bytes.Buffer
	hInfo := slog.NewJSONHandler(&infoBuf, &slog.HandlerOptions{Level: slog.LevelInfo})
	hWarn := slog.NewJSONHandler(&warnBuf, &slog.HandlerOptions{Level: slog.LevelWarn})
	multi := NewMultiHandler(hInfo, hWarn)

	if !multi.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("expected MultiHandler enabled when at least one child accepts Info")
	}
	if multi.Enabled(context.Background(), slog.LevelDebug) {
		t.Fatal("expected MultiHandler disabled when no child accepts Debug")
	}

	logger := slog.New(multi).With("svc", "identity").WithGroup("ctx")
	logger.Info("info only", "k", 1)
	if infoBuf.Len() == 0 || warnBuf.Len() != 0 {
		t.Fatalf("expected info log only in infoBuf; info=%q warn=%q", infoBuf.String(), warnBuf.String())
	}

	logger.Warn("both handlers", "k", 2)
	if !strings.Contains(infoBuf.String(), "both handlers") || !strings.Contains(warnBuf.String(), "both handlers") {
		t.Fatalf("expected warn log in both handlers; info=%q warn=%q", infoBuf.String(), warnBuf.String())
	}

	// Error joining from failing child handler
	boom := errors.New("sink failed")
	errMulti := NewMultiHandler(hInfo, failingLogHandler{err: boom})
	if err := errMulti.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelInfo, "fail", 0)); !errors.Is(err, boom) {
		t.Fatalf("expected joined sink error, got %v", err)
	}

	// levelFilterHandler direct Handle below minLevel is a silent no-op
	lf := &levelFilterHandler{next: failingLogHandler{err: boom}, minLevel: slog.LevelWarn}
	if lf.Enabled(context.Background(), slog.LevelInfo) {
		t.Fatal("expected levelFilterHandler disabled for Info when minLevel=Warn")
	}
	if err := lf.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelInfo, "skip", 0)); err != nil {
		t.Fatalf("expected skipped record to return nil, got %v", err)
	}
}

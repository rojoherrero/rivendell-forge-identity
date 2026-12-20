package httpadapter_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	httpadapter "github.com/rojoherrero/rivendell-forge-identity/internal/adapter/http"
	"github.com/rojoherrero/rivendell-forge-identity/internal/domain"
	"github.com/rojoherrero/rivendell-forge-identity/internal/observability"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func setupTestTracer(t *testing.T) *tracetest.SpanRecorder {
	t.Helper()
	prevTP := otel.GetTracerProvider()
	prevProp := otel.GetTextMapPropagator()
	t.Cleanup(func() {
		otel.SetTracerProvider(prevTP)
		otel.SetTextMapPropagator(prevProp)
	})

	sr := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(sr))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	otel.SetTracerProvider(tp)
	otel.SetTextMapPropagator(propagation.NewCompositeTextMapPropagator(
		propagation.TraceContext{},
		propagation.Baggage{},
	))
	return sr
}

func spanAttrMap(attrs []attribute.KeyValue) map[string]any {
	out := make(map[string]any, len(attrs))
	for _, a := range attrs {
		out[string(a.Key)] = a.Value.AsInterface()
	}
	return out
}

func TestHTTPTracingMiddlewareExtractsW3CSkipsProbesAndCorrelatesLogs(t *testing.T) {
	sr := setupTestTracer(t)

	var logBuf bytes.Buffer
	logger := slog.New(observability.NewTraceLogHandler(slog.NewJSONHandler(&logBuf, nil)))

	id := sampleIdentity()
	claims := domain.Claims{Subject: id.ID, Email: id.Email, Roles: id.Roles}
	auth := &stubAuth{
		jwks: domain.JWKS{Keys: []domain.JWK{{Kid: "k1"}}},
		verifyFn: func(string) (domain.Claims, error) {
			return claims, nil
		},
	}
	idents := &stubIdentities{
		getFn: func(_ context.Context, _ domain.Claims, _ uuid.UUID) (domain.Identity, error) {
			return domain.Identity{}, errors.New("unexpected db failure")
		},
	}

	h := httpadapter.NewServer(auth, idents, func(context.Context) error { return nil }, logger).Handler()

	// 1. /healthz and /readyz MUST NOT create spans or emit trace_id in logs
	for _, probe := range []string{"/healthz", "/readyz"} {
		logBuf.Reset()
		req := httptest.NewRequest(http.MethodGet, probe, nil)
		req.Header.Set("traceparent", "00-4bf92f3577b34da6a3ce929d0e0e4736-00f067aa0ba902b7-01")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s returned %d", probe, rec.Code)
		}
		var logRow map[string]any
		if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &logRow); err != nil {
			t.Fatalf("unmarshal %s log: %v", probe, err)
		}
		if _, hasTrace := logRow["trace_id"]; hasTrace {
			t.Fatalf("expected no trace_id for %s log, got %+v", probe, logRow)
		}
	}
	if ended := sr.Ended(); len(ended) != 0 {
		t.Fatalf("expected 0 spans for health probes, got %d", len(ended))
	}

	// 2. Normal endpoint extracts W3C traceparent, creates SERVER span, attaches forge.request_id & correlates JSON log
	logBuf.Reset()
	parentTraceID := "4bf92f3577b34da6a3ce929d0e0e4736"
	parentSpanID := "00f067aa0ba902b7"
	req := httptest.NewRequest(http.MethodGet, "/.well-known/jwks.json", nil)
	req.Header.Set("traceparent", "00-"+parentTraceID+"-"+parentSpanID+"-01")
	req.Header.Set("tracestate", "forge=rivendell")
	req.Header.Set("X-Request-Id", "req-trace-123")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 jwks, got %d", rec.Code)
	}

	ended := sr.Ended()
	if len(ended) != 1 {
		t.Fatalf("expected 1 span, got %d", len(ended))
	}
	sp := ended[0]
	if sp.SpanKind() != trace.SpanKindServer {
		t.Fatalf("expected SpanKindServer, got %v", sp.SpanKind())
	}
	if sp.SpanContext().TraceID().String() != parentTraceID {
		t.Fatalf("expected inherited trace_id %s, got %s", parentTraceID, sp.SpanContext().TraceID().String())
	}
	if sp.Parent().SpanID().String() != parentSpanID {
		t.Fatalf("expected parent span_id %s, got %s", parentSpanID, sp.Parent().SpanID().String())
	}
	if sp.Status().Code == codes.Error {
		t.Fatalf("expected non-error span status for 200, got %+v", sp.Status())
	}
	attrs := spanAttrMap(sp.Attributes())
	if attrs["http.request.method"] != "GET" ||
		attrs["url.path"] != "/.well-known/jwks.json" ||
		attrs["http.response.status_code"] != int64(200) ||
		attrs["forge.request_id"] != "req-trace-123" ||
		attrs["http.route"] != "/.well-known/jwks.json" {
		t.Fatalf("unexpected span attributes: %+v", attrs)
	}

	var logRow map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(logBuf.Bytes()), &logRow); err != nil {
		t.Fatalf("unmarshal traced log: %v", err)
	}
	if logRow["trace_id"] != parentTraceID || logRow["span_id"] != sp.SpanContext().SpanID().String() {
		t.Fatalf("log trace correlation mismatch: log=%+v span=%s", logRow, sp.SpanContext().SpanID().String())
	}

	// 3. 5xx response marks span status as codes.Error and normalizes route pattern
	req500 := httptest.NewRequest(http.MethodGet, "/v1/identities/"+id.ID.String(), nil)
	req500.Header.Set("Authorization", "Bearer ok")
	req500.Header.Set("X-Request-Id", "req-500")
	rec500 := httptest.NewRecorder()
	h.ServeHTTP(rec500, req500)
	if rec500.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec500.Code)
	}

	ended = sr.Ended()
	if len(ended) != 2 {
		t.Fatalf("expected 2 spans total, got %d", len(ended))
	}
	errSpan := ended[1]
	if errSpan.Status().Code != codes.Error {
		t.Fatalf("expected codes.Error on 500 response, got %+v", errSpan.Status())
	}
	errAttrs := spanAttrMap(errSpan.Attributes())
	if errAttrs["http.response.status_code"] != int64(500) ||
		errAttrs["http.route"] != "/v1/identities/{identity_id}" ||
		errAttrs["forge.request_id"] != "req-500" {
		t.Fatalf("unexpected 500 span attributes: %+v", errAttrs)
	}
}

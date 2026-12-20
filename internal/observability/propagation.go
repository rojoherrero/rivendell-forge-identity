package observability

import (
	"context"
	"strings"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
)

const (
	// HeaderTraceparent is the lowercase W3C Trace Context traceparent header key.
	HeaderTraceparent = "traceparent"
	// HeaderTracestate is the lowercase W3C Trace Context tracestate header key.
	HeaderTracestate = "tracestate"
)

// CaptureTraceContext serializes the active span context from ctx into W3C
// traceparent and tracestate values. Both strings are empty when ctx carries no
// valid span context.
func CaptureTraceContext(ctx context.Context) (traceparent, tracestate string) {
	carrier := propagation.MapCarrier{}
	otel.GetTextMapPropagator().Inject(ctx, carrier)
	return carrier[HeaderTraceparent], carrier[HeaderTracestate]
}

// ExtractTraceContext reconstructs a context carrying a remote parent span
// context from persisted W3C traceparent and tracestate values. When both are
// empty, ctx is returned unchanged.
func ExtractTraceContext(ctx context.Context, traceparent, tracestate string) context.Context {
	tp := strings.TrimSpace(traceparent)
	ts := strings.TrimSpace(tracestate)
	if tp == "" && ts == "" {
		return ctx
	}
	carrier := propagation.MapCarrier{}
	if tp != "" {
		carrier[HeaderTraceparent] = tp
	}
	if ts != "" {
		carrier[HeaderTracestate] = ts
	}
	return otel.GetTextMapPropagator().Extract(ctx, carrier)
}

// InjectTraceHeaders writes lowercase W3C traceparent and tracestate headers
// derived from ctx via setHeader, omitting any empty values.
func InjectTraceHeaders(ctx context.Context, setHeader func(key, value string)) {
	tp, ts := CaptureTraceContext(ctx)
	if tp != "" {
		setHeader(HeaderTraceparent, tp)
	}
	if ts != "" {
		setHeader(HeaderTracestate, ts)
	}
}

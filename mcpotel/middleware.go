package mcpotel

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

// Config controls the behavior of the OpenTelemetry middleware.
type Config struct {
	// ServiceName is used as the OTel service.name resource attribute.
	// Required.
	ServiceName string

	// ServiceVersion is used as the service.version resource attribute.
	// Optional.
	ServiceVersion string

	// TracerProvider supplies the tracer. Defaults to otel.GetTracerProvider().
	TracerProvider trace.TracerProvider

	// MeterProvider supplies the meter. Defaults to otel.GetMeterProvider().
	MeterProvider metric.MeterProvider

	// Filter returns false for methods that should not be instrumented.
	// When nil, all methods are instrumented.
	Filter func(method string) bool

	// RedactError controls the span status description recorded for a failed
	// call. Error messages from tool handlers may contain PII (e.g., user
	// emails, file paths). This function lets you sanitize or classify them.
	//
	// It does not affect error.type, which always follows the OTel MCP
	// conventions: "tool_error" for a tool result with isError set, the
	// JSON-RPC error code for a protocol error, and the Go type name
	// otherwise. So a full message never becomes a metric attribute.
	//
	// When nil, defaults to the Go error type name only (e.g.,
	// "*json.SyntaxError"), not the full message. Set to ErrorMessageFull
	// to record complete error messages if your errors are known to be PII-free.
	RedactError func(err error) string

	// RedactURI controls how resource URIs are recorded in spans and metrics.
	// URIs may contain user-identifiable paths or query parameters.
	//
	// When nil, defaults to URISchemeOnly: only the scheme is recorded
	// (e.g., "file://", "user://"). This is the privacy-safe default and
	// keeps the library's posture consistent with RedactError.
	//
	// To record full URIs verbatim, set this explicitly to URIFull. Only do
	// this when you control the URI namespace and are confident the paths
	// contain no user-identifiable data.
	RedactURI func(uri string) string

	// Propagator carries trace context in the request's `_meta`. Middleware
	// extracts it, linking the server's spans to the caller's trace;
	// ClientMiddleware injects it into outgoing requests. Defaults to
	// otel.GetTextMapPropagator().
	//
	// MCP revision 2026-07-28 documents the OpenTelemetry convention for
	// `_meta` (SEP-414) using the unprefixed W3C key names `traceparent`,
	// `tracestate` and `baggage`, which is exactly what the standard
	// propagators read. Note that the OTel global default is a NO-OP
	// propagator: an application that never calls otel.SetTextMapPropagator
	// gets no propagation, here or anywhere else in its stack. Set one, or set
	// this field, to opt in.
	Propagator propagation.TextMapPropagator
}

// resolved holds the immutable, pre-computed state for the middleware.
// Created once during Middleware() and captured by the closure.
type resolved struct {
	spanKind   trace.SpanKind
	tracer     trace.Tracer
	meters     *meters
	notErrors  map[int64]struct{}
	redactErr  func(error) string
	redactURI  func(string) string
	filter     func(string) bool
	propagator propagation.TextMapPropagator
}

// side is what differs between instrumenting the receiving end of a call
// (the server, Middleware) and the sending end (the client, ClientMiddleware).
type side struct {
	spanKind            trace.SpanKind
	durationMetric      string
	durationDescription string
	// notErrors are the JSON-RPC codes that do not mark a call as failed on
	// this side. Nil means every code does.
	notErrors map[int64]struct{}
}

var (
	serverSide = side{
		spanKind:            trace.SpanKindServer,
		durationMetric:      "mcp.server.operation.duration",
		durationDescription: "Duration of MCP server operations",
		notErrors:           callerErrorCodes,
	}
	clientSide = side{
		spanKind:            trace.SpanKindClient,
		durationMetric:      "mcp.client.operation.duration",
		durationDescription: "Duration of MCP client operations",
	}
)

func resolve(cfg Config, sd side) resolved {
	tp := cfg.TracerProvider
	if tp == nil {
		tp = otel.GetTracerProvider()
	}

	mp := cfg.MeterProvider
	if mp == nil {
		mp = otel.GetMeterProvider()
	}

	redactErr := cfg.RedactError
	if redactErr == nil {
		redactErr = errorTypeName
	}

	redactURI := cfg.RedactURI
	if redactURI == nil {
		redactURI = URISchemeOnly
	}

	propagator := cfg.Propagator
	if propagator == nil {
		propagator = otel.GetTextMapPropagator()
	}

	tracer := tp.Tracer(
		instrumentationName,
		trace.WithInstrumentationVersion(instrumentationVersion()),
	)

	m, err := newMeters(mp, sd)
	if err != nil {
		// Metric registration should not fail in practice. If it does, the
		// middleware still works (spans continue to be recorded), but the
		// duration histogram will be silently absent from the metric
		// pipeline. Surface the failure so operators notice before the
		// dashboard goes empty.
		slog.Error(
			"mcpotel: metric registration failed; continuing without metrics",
			"err", err,
			"service", cfg.ServiceName,
		)
		m = nil
	}

	return resolved{
		spanKind:   sd.spanKind,
		tracer:     tracer,
		meters:     m,
		notErrors:  sd.notErrors,
		redactErr:  redactErr,
		redactURI:  redactURI,
		filter:     cfg.Filter,
		propagator: propagator,
	}
}

// Middleware returns an MCP middleware that instruments every incoming method
// call with OpenTelemetry spans and metrics.
//
// Usage:
//
//	server := mcp.NewServer(impl, opts)
//	server.AddReceivingMiddleware(mcpotel.Middleware(mcpotel.Config{
//	    ServiceName: "my-mcp-server",
//	}))
func Middleware(cfg Config) mcp.Middleware {
	r := resolve(cfg, serverSide)

	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if r.filter != nil && !r.filter(method) {
				return next(ctx, method, req)
			}

			displayTarget := displayedTarget(method, extractTarget(method, req), r.redactURI)
			attrs := requestAttrs(method, displayTarget)

			// SEP-414: link this span to the caller's trace by extracting W3C
			// trace context from the request's `_meta` BEFORE starting the
			// span. Extracting afterwards would produce a root span and lose
			// the parent link, which is the whole point of propagation.
			//
			// Extract against a request with no `_meta` is a no-op that
			// returns ctx unchanged, so an uninstrumented caller still gets a
			// normal root span here.
			ctx = r.propagator.Extract(ctx, carrierFor(req))

			ctx, span := r.tracer.Start(ctx, spanName(method, displayTarget),
				trace.WithSpanKind(r.spanKind),
				trace.WithAttributes(attrs...),
				trace.WithAttributes(sessionAttrs(req)...),
			)
			defer span.End()

			start := time.Now()
			result, err := next(ctx, method, req)
			duration := time.Since(start)

			classifyOutcome(result, err, r.notErrors, r.redactErr).record(span, &attrs)

			if r.meters != nil {
				r.meters.recordDuration(ctx, duration, attrs)
			}

			return result, err
		}
	}
}

// requestAttrs builds the attributes shared by the span and the duration
// metric. Each distinct combination of them is a separate metric series, so
// anything unique per session or per request belongs in sessionAttrs instead.
// Pre-allocates for the largest case: method + target + status code + error.
func requestAttrs(method, target string) []attribute.KeyValue {
	attrs := make([]attribute.KeyValue, 0, 4)
	attrs = append(attrs, AttrMCPMethodName.String(method))
	appendTargetAttrs(&attrs, method, target)
	return attrs
}

// sessionAttrs builds the attributes recorded on the span only. The OTel MCP
// conventions list mcp.session.id for spans and not for metrics, where every
// new session would add a series.
func sessionAttrs(req mcp.Request) []attribute.KeyValue {
	// isNilRef rather than `== nil`: GetSession returns the request's session
	// field verbatim, so an unpopulated one is a typed nil and ID() would
	// read a field off the nil receiver.
	session := req.GetSession()
	if isNilRef(session) {
		return nil
	}
	id := session.ID()
	if id == "" {
		return nil
	}
	return []attribute.KeyValue{AttrMCPSessionID.String(id)}
}

// --- Built-in redaction functions ---

// ErrorMessageFull records the complete error message. Use this only when
// you are confident your error messages never contain PII.
func ErrorMessageFull(err error) string {
	return err.Error()
}

// errorTypeName returns the Go type name of the error (e.g., "*json.SyntaxError").
// This is the default RedactError behavior: safe because type names are
// developer-defined and never contain user data.
func errorTypeName(err error) string {
	return fmt.Sprintf("%T", err)
}

// URISchemeOnly records only the URI scheme (e.g., "file://", "miro://").
// This is the default RedactURI behavior. Use it explicitly to document intent.
func URISchemeOnly(uri string) string {
	if u, err := url.Parse(uri); err == nil && u.Scheme != "" {
		return u.Scheme + "://"
	}
	return "unknown://"
}

// URIFull records the complete URI verbatim. Use this only when you control
// the URI namespace and are confident the paths contain no PII (e.g., opaque
// IDs from your own system).
//
// Setting RedactURI: URIFull is the explicit opt-out from the privacy-safe
// default (URISchemeOnly).
func URIFull(uri string) string {
	return uri
}

// --- Built-in filters ---

// defaultProtocolChatterMethods enumerates the MCP protocol housekeeping
// methods that DefaultProtocolFilter drops. Keep this list narrow: each
// addition silently removes signal from telemetry, which is harder to debug
// than the noise it removes.
var defaultProtocolChatterMethods = map[string]struct{}{
	"notifications/initialized":        {},
	"notifications/cancelled":          {},
	"notifications/progress":           {},
	"notifications/roots/list_changed": {},
	"ping":                             {},
	"tools/list":                       {},
	"resources/list":                   {},
	"resources/templates/list":         {},
	"prompts/list":                     {},
}

// DefaultProtocolFilter returns false for MCP protocol housekeeping methods
// that tend to dominate telemetry without carrying diagnostic value. It
// returns true for everything else, including tools/call, resources/read,
// prompts/get, and server/discover.
//
// ping stays in the drop list even though protocol revision 2026-07-28 removed
// the method: the SDK negotiates versions, so an older client can still send
// one. server/discover is deliberately NOT dropped. It replaced initialize as
// the connection-time call, and connection establishment is diagnostic signal
// rather than chatter.
//
// Pass it to Config.Filter to reduce metric cardinality and span volume on
// high-traffic servers:
//
//	mcpotel.Middleware(mcpotel.Config{
//	    ServiceName: "my-server",
//	    Filter:      mcpotel.DefaultProtocolFilter,
//	})
//
// Currently filtered methods:
//
//	notifications/initialized
//	notifications/cancelled
//	notifications/progress
//	notifications/roots/list_changed
//	ping
//	tools/list
//	resources/list
//	resources/templates/list
//	prompts/list
//
// This list is intentionally conservative. To filter additional methods,
// compose your own filter:
//
//	Filter: func(method string) bool {
//	    if !mcpotel.DefaultProtocolFilter(method) {
//	        return false
//	    }
//	    return method != "server/discover" // also drop the discovery call
//	}
func DefaultProtocolFilter(method string) bool {
	_, chatter := defaultProtocolChatterMethods[method]
	return !chatter
}

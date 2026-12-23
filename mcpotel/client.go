package mcpotel

import (
	"context"
	"maps"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/trace"
)

// ClientMiddleware returns an MCP middleware that instruments every outgoing
// request and notification with an OpenTelemetry CLIENT span and the
// mcp.client.operation.duration metric, and injects the trace context into the
// request's `params._meta` (SEP-414). A server instrumented with Middleware
// then continues the client's trace instead of starting a new one.
//
// It takes the same Config as Middleware, with the same privacy defaults:
// RedactError, RedactURI and Filter behave identically, and Propagator is used
// to inject rather than extract.
//
// Every JSON-RPC error code marks the call as failed here, including the
// caller-error codes that Middleware does not count as errors. The OTel MCP
// semantic conventions define the two sides this way.
//
// Usage:
//
//	client := mcp.NewClient(impl, opts)
//	client.AddSendingMiddleware(mcpotel.ClientMiddleware(mcpotel.Config{
//	    ServiceName: "my-mcp-client",
//	}))
//
// It also instruments requests a server sends to its client, such as
// sampling or elicitation:
//
//	server.AddSendingMiddleware(mcpotel.ClientMiddleware(cfg))
//
// A request sent with nil params has no `_meta` to write to, so its span is
// recorded but no trace context is injected.
func ClientMiddleware(cfg Config) mcp.Middleware {
	r := resolve(cfg, clientSide)

	return func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			if r.filter != nil && !r.filter(method) {
				return next(ctx, method, req)
			}

			displayTarget := displayedTarget(method, extractTarget(method, req), r.redactURI)
			attrs := requestAttrs(method, displayTarget)

			ctx, span := r.tracer.Start(ctx, spanName(method, displayTarget),
				trace.WithSpanKind(r.spanKind),
				trace.WithAttributes(attrs...),
				trace.WithAttributes(sessionAttrs(req)...),
			)
			defer span.End()

			// Inject AFTER starting the span, so the server's parent is this
			// client span rather than whatever span the caller had open.
			r.inject(ctx, req)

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

// inject writes the trace context from ctx into the request's `_meta`.
//
// It writes into a copy of the existing map and sets the copy back, so trace
// keys never land in a `_meta` map the caller shares between several requests.
// (go-sdk itself still adds its own io.modelcontextprotocol/* keys to the
// caller's map; that is outside this middleware.)
func (r resolved) inject(ctx context.Context, req mcp.Request) {
	params := req.GetParams()
	if isNilRef(params) {
		return
	}
	meta := maps.Clone(params.GetMeta())
	if meta == nil {
		meta = make(map[string]any, 3)
	}
	r.propagator.Inject(ctx, metaCarrier(meta))
	if len(meta) > 0 {
		params.SetMeta(meta)
	}
}

package mcpotel_test

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/olgasafonova/mcp-otel-go/mcpotel"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// pair is an instrumented client and server sharing one tracer provider, so
// both sides' spans land in the same exporter.
type pair struct {
	cs      *mcp.ClientSession
	spans   *tracetest.InMemoryExporter
	metrics *sdkmetric.ManualReader
	// received is the _meta of the last greet call as the server saw it.
	received *atomic.Pointer[map[string]any]
}

func setupPair(t *testing.T, clientCfg mcpotel.Config) pair {
	t.Helper()

	spans := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans))
	t.Cleanup(func() { _ = tp.Shutdown(context.Background()) })

	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))
	t.Cleanup(func() { _ = mp.Shutdown(context.Background()) })

	prop := propagation.TraceContext{}

	s := mcp.NewServer(testImpl, nil)
	s.AddReceivingMiddleware(mcpotel.Middleware(mcpotel.Config{
		ServiceName: "server", TracerProvider: tp, MeterProvider: mp, Propagator: prop,
	}))
	received := new(atomic.Pointer[map[string]any])
	mcp.AddTool(s, &mcp.Tool{Name: "greet"}, func(_ context.Context, req *mcp.CallToolRequest, _ map[string]any) (*mcp.CallToolResult, any, error) {
		meta := req.Params.GetMeta()
		received.Store(&meta)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "hi"}}}, nil, nil
	})

	clientCfg.TracerProvider, clientCfg.MeterProvider, clientCfg.Propagator = tp, mp, prop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)

	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })

	c := mcp.NewClient(testImpl, nil)
	c.AddSendingMiddleware(mcpotel.ClientMiddleware(clientCfg))
	cs, err := c.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })

	return pair{cs: cs, spans: spans, metrics: reader, received: received}
}

// findSpanKind finds the span with the given name and kind; client and server
// spans for one call share a name.
func findSpanKind(spans tracetest.SpanStubs, name string, kind trace.SpanKind) *tracetest.SpanStub {
	for i := range spans {
		if spans[i].Name == name && spans[i].SpanKind == kind {
			return &spans[i]
		}
	}
	return nil
}

// callRecord is what one side wrote about a tool call: its span status, and the
// rpc.status_code and error.type on its span and its metric.
type callRecord struct {
	status                      codes.Code
	spanCode, spanErrorType     string
	metricCode, metricErrorType string
}

// recorded returns what the side with the given span kind and metric wrote
// about a call to tool.
func (p pair) recorded(t *testing.T, tool string, kind trace.SpanKind, metric string) callRecord {
	t.Helper()
	span := findSpanKind(p.spans.GetSpans(), "tools/call "+tool, kind)
	if span == nil {
		t.Fatalf("no %v span for %s", kind, tool)
	}
	points := dataPoints(t, p.metrics, metric)
	return callRecord{
		status:          span.Status.Code,
		spanCode:        spanAttr(*span, "rpc.status_code"),
		spanErrorType:   spanAttr(*span, "error.type"),
		metricCode:      metricAttr(points, tool, "rpc.status_code"),
		metricErrorType: metricAttr(points, tool, "error.type"),
	}
}

func TestClientMiddleware_ServerSpanJoinsClientTrace(t *testing.T) {
	p := setupPair(t, mcpotel.Config{ServiceName: "client"})

	if _, err := p.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "greet"}); err != nil {
		t.Fatal(err)
	}

	spans := p.spans.GetSpans()
	client := findSpanKind(spans, "tools/call greet", trace.SpanKindClient)
	server := findSpanKind(spans, "tools/call greet", trace.SpanKindServer)
	if client == nil || server == nil {
		t.Fatalf("want a client and a server span, got: %v", spanNames(spans))
	}

	if server.SpanContext.TraceID() != client.SpanContext.TraceID() {
		t.Errorf("server span is in trace %s, client span in %s", server.SpanContext.TraceID(), client.SpanContext.TraceID())
	}
	if server.Parent.SpanID() != client.SpanContext.SpanID() {
		t.Errorf("server span parent = %s, want the client span %s", server.Parent.SpanID(), client.SpanContext.SpanID())
	}
	if !server.Parent.IsRemote() {
		t.Error("server span parent should be remote")
	}

	assertAttribute(t, client, "gen_ai.tool.name", "greet")
	if client.Status.Code != codes.Unset {
		t.Errorf("client span status on success: got %v, want Unset", client.Status.Code)
	}
}

func TestClientMiddleware_ParentIsCallersSpan(t *testing.T) {
	p := setupPair(t, mcpotel.Config{ServiceName: "client"})

	// The application's own span should become the client span's parent.
	tracer := sdktrace.NewTracerProvider().Tracer("app")
	ctx, app := tracer.Start(context.Background(), "app")
	defer app.End()

	if _, err := p.cs.CallTool(ctx, &mcp.CallToolParams{Name: "greet"}); err != nil {
		t.Fatal(err)
	}

	client := findSpanKind(p.spans.GetSpans(), "tools/call greet", trace.SpanKindClient)
	if client == nil {
		t.Fatal("no client span")
	}
	if client.Parent.SpanID() != app.SpanContext().SpanID() {
		t.Errorf("client span parent = %s, want the app span %s", client.Parent.SpanID(), app.SpanContext().SpanID())
	}
}

func TestClientMiddleware_DoesNotModifyCallersMeta(t *testing.T) {
	p := setupPair(t, mcpotel.Config{ServiceName: "client"})

	shared := map[string]any{"example.com/request-tag": "a"}
	params := &mcp.CallToolParams{Name: "greet"}
	params.SetMeta(shared)

	if _, err := p.cs.CallTool(context.Background(), params); err != nil {
		t.Fatal(err)
	}

	// go-sdk itself writes its io.modelcontextprotocol/* keys into the
	// caller's map, so only our own keys are checked here.
	for _, key := range []string{"traceparent", "tracestate"} {
		if _, found := shared[key]; found {
			t.Errorf("%s was written into the caller's _meta map: %v", key, shared)
		}
	}
	// Check what reached the server, not params: since go-sdk v1.9.0,
	// CallTool may send a copy of params, so the middleware's _meta is
	// not visible on the caller's struct.
	got := p.received.Load()
	if got == nil {
		t.Fatal("server never saw the greet call")
	}
	sent := *got
	if sent["traceparent"] == nil {
		t.Errorf("traceparent not injected into the request's _meta: %v", sent)
	}
	if sent["example.com/request-tag"] != "a" {
		t.Errorf("existing _meta entry lost: %v", sent)
	}
}

// One call to an unknown tool, seen from both sides: the OTel MCP conventions
// count -32602 as an error on the client and not on the server.
func TestClientMiddleware_CallerErrorFailsOnlyTheClient(t *testing.T) {
	p := setupPair(t, mcpotel.Config{ServiceName: "client"})

	if _, err := p.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "nonexistent"}); err == nil {
		t.Fatal("expected an error calling a nonexistent tool")
	}

	tests := []struct {
		kind   trace.SpanKind
		metric string
		want   callRecord
	}{
		{trace.SpanKindClient, "mcp.client.operation.duration", callRecord{
			status:   codes.Error,
			spanCode: "-32602", spanErrorType: "-32602",
			metricCode: "-32602", metricErrorType: "-32602",
		}},
		{trace.SpanKindServer, "mcp.server.operation.duration", callRecord{
			status:     codes.Unset,
			spanCode:   "-32602",
			metricCode: "-32602",
		}},
	}
	for _, tc := range tests {
		t.Run(tc.kind.String(), func(t *testing.T) {
			if got := p.recorded(t, "nonexistent", tc.kind, tc.metric); got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestClientMiddleware_Filter(t *testing.T) {
	p := setupPair(t, mcpotel.Config{
		ServiceName: "client",
		Filter:      func(method string) bool { return method != "tools/call" },
	})

	if _, err := p.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "greet"}); err != nil {
		t.Fatal(err)
	}

	spans := p.spans.GetSpans()
	if findSpanKind(spans, "tools/call greet", trace.SpanKindClient) != nil {
		t.Error("filtered method still got a client span")
	}
	// Filtered means not instrumented: no trace context is sent either, so
	// the server span is a root.
	server := findSpanKind(spans, "tools/call greet", trace.SpanKindServer)
	if server == nil {
		t.Fatal("no server span")
	}
	if server.Parent.IsValid() {
		t.Error("server span has a parent although the client call was filtered")
	}
}

func TestClientMiddleware_RecordsClientMetric(t *testing.T) {
	p := setupPair(t, mcpotel.Config{ServiceName: "client"})

	if _, err := p.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "greet"}); err != nil {
		t.Fatal(err)
	}

	var rm metricdata.ResourceMetrics
	if err := p.metrics.Collect(context.Background(), &rm); err != nil {
		t.Fatal(err)
	}
	if !findMetric(rm, "mcp.client.operation.duration") {
		t.Error("expected mcp.client.operation.duration to be recorded")
	}
	if !findMetric(rm, "mcp.server.operation.duration") {
		t.Error("server metric should still be recorded alongside")
	}
}

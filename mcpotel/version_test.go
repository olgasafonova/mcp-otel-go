package mcpotel

import (
	"context"
	"runtime/debug"
	"testing"

	"go.opentelemetry.io/otel/sdk/instrumentation"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
)

func TestVersionFrom(t *testing.T) {
	dep := func(mod debug.Module) *debug.BuildInfo {
		return &debug.BuildInfo{
			Main: debug.Module{Path: "example.com/app", Version: "v9.9.9"},
			Deps: []*debug.Module{{Path: "example.com/other", Version: "v1.0.0"}, &mod},
		}
	}

	tests := []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"dependency", dep(debug.Module{Path: modulePath, Version: "v0.3.1"}), "0.3.1"},
		{"main module", &debug.BuildInfo{Main: debug.Module{Path: modulePath, Version: "v0.3.1"}}, "0.3.1"},
		{"main module, devel", &debug.BuildInfo{Main: debug.Module{Path: modulePath, Version: "(devel)"}}, ""},
		{"replaced by a fork", dep(debug.Module{Path: modulePath, Version: "v0.3.1",
			Replace: &debug.Module{Path: "example.com/fork", Version: "v0.4.0"}}), "0.4.0"},
		{"replaced by a local directory", dep(debug.Module{Path: modulePath, Version: "v0.3.1",
			Replace: &debug.Module{Path: "../mcp-otel-go"}}), ""},
		{"not in the build", dep(debug.Module{Path: "example.com/unrelated", Version: "v2.0.0"}), ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := versionFrom(tc.info); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// Spans and metrics must both report the resolved version on their scope.
func TestScopeCarriesInstrumentationVersion(t *testing.T) {
	original := instrumentationVersion
	instrumentationVersion = func() string { return "1.2.3" }
	t.Cleanup(func() { instrumentationVersion = original })

	ctx := context.Background()
	spans := tracetest.NewInMemoryExporter()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSyncer(spans))
	reader := sdkmetric.NewManualReader()
	mp := sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader))

	r := resolve(Config{TracerProvider: tp, MeterProvider: mp}, serverSide)
	_, span := r.tracer.Start(ctx, "probe")
	span.End()
	r.meters.recordDuration(ctx, 0, nil)

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(ctx, &rm); err != nil {
		t.Fatal(err)
	}

	scopes := map[string]instrumentation.Scope{
		"span":   spans.GetSpans()[0].InstrumentationScope,
		"metric": rm.ScopeMetrics[0].Scope,
	}
	for signal, scope := range scopes {
		if scope.Name != instrumentationName || scope.Version != "1.2.3" {
			t.Errorf("%s scope: got %s@%s, want %s@1.2.3", signal, scope.Name, scope.Version, instrumentationName)
		}
	}
}

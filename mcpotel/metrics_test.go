package mcpotel_test

import (
	"context"
	"slices"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/olgasafonova/mcp-otel-go/mcpotel"
)

// TestDurationBuckets pins the bucket boundaries of both duration metrics.
// Changing them is a breaking change: histograms recorded before and after no
// longer line up.
func TestDurationBuckets(t *testing.T) {
	want := []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}

	p := setupPair(t, mcpotel.Config{ServiceName: "client"})
	if _, err := p.cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "greet"}); err != nil {
		t.Fatal(err)
	}

	for _, metric := range []string{"mcp.server.operation.duration", "mcp.client.operation.duration"} {
		points := dataPoints(t, p.metrics, metric)
		if len(points) == 0 {
			t.Fatalf("%s: no data points", metric)
		}
		if got := points[0].Bounds; !slices.Equal(got, want) {
			t.Errorf("%s: bucket boundaries: got %v, want %v", metric, got, want)
		}
	}
}

package mcpotel

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// meters holds the registered OTel metric instruments.
type meters struct {
	operationDuration metric.Float64Histogram
}

// durationBuckets are the bucket boundaries, in seconds, that the OTel MCP
// conventions recommend for the operation duration metrics. The SDK's default
// boundaries suit milliseconds: with those, every call under 5 seconds lands
// in one bucket. A View on the MeterProvider can still replace these.
var durationBuckets = []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300}

// newMeters creates the MCP metric instruments for one side of the connection
// from the given MeterProvider.
func newMeters(mp metric.MeterProvider, sd side) (*meters, error) {
	meter := mp.Meter(
		instrumentationName,
		metric.WithInstrumentationVersion(instrumentationVersion()),
	)

	opDuration, err := meter.Float64Histogram(
		sd.durationMetric,
		metric.WithDescription(sd.durationDescription),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(durationBuckets...),
	)
	if err != nil {
		return nil, err
	}

	return &meters{
		operationDuration: opDuration,
	}, nil
}

// recordDuration records the operation duration with method and error attributes.
func (m *meters) recordDuration(ctx context.Context, duration time.Duration, attrs []attribute.KeyValue) {
	m.operationDuration.Record(
		ctx,
		duration.Seconds(),
		metric.WithAttributes(attrs...),
	)
}

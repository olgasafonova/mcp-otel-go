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

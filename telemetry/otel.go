package telemetry

import (
	"context"
	"errors"

	"github.com/godeps/gopi"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Observer records bounded, content-free event dimensions to caller-owned
// OTel instruments. Replay observations and provider attempts are distinct.
// Use durable receipts, not observation counters, for usage accounting.
type Observer struct {
	count   metric.Int64Counter
	elapsed metric.Float64Histogram
	tracer  trace.Tracer
}

func NewObserver(m metric.Meter, t trace.Tracer) (*Observer, error) {
	if m == nil {
		return nil, errors.New("explicit meter required")
	}
	c, err := m.Int64Counter("gopi.loop.observations")
	if err != nil {
		return nil, err
	}
	h, err := m.Float64Histogram("gopi.loop.duration", metric.WithUnit("s"))
	if err != nil {
		return nil, err
	}
	return &Observer{c, h, t}, nil
}
func (o *Observer) Observe(ctx context.Context, e gopi.Event) {
	attrs := []attribute.KeyValue{attribute.String("event", string(e.Kind)), attribute.Bool("model_attempted", e.Attempted), attribute.Bool("failed", e.Failed)}
	o.count.Add(ctx, 1, metric.WithAttributes(attrs...))
	if e.Duration > 0 {
		o.elapsed.Record(ctx, e.Duration.Seconds(), metric.WithAttributes(attrs...))
	}
	if o.tracer != nil {
		_, span := o.tracer.Start(ctx, "gopi."+string(e.Kind), trace.WithAttributes(attrs...))
		span.End()
	}
}
func (o *Observer) Hook(ctx context.Context) func(gopi.Event) {
	return func(e gopi.Event) { o.Observe(ctx, e) }
}

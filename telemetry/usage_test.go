package telemetry_test

import (
	"github.com/godeps/gopi"
	"github.com/godeps/gopi/telemetry"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/metric/noop"
	tracenoop "go.opentelemetry.io/otel/trace/noop"
	"testing"
)

func TestCostCoverage(t *testing.T) {
	e, err := telemetry.Cost(gopi.UsageSummary{ReportedSteps: 1, InputTokens: 1000000, OutputTokens: 500000, CacheReadTokens: 1000000, CacheWriteTokens: 1000000}, 2, telemetry.Price{Input: 1000000, Output: 2000000, CacheRead: 100000, CacheWrite: 200000})
	require.NoError(t, err)
	require.EqualValues(t, 2300000, e.MicroUSD)
	require.False(t, e.Complete)
	_, err = telemetry.Cost(gopi.UsageSummary{InputTokens: -1}, 1, telemetry.Price{})
	require.Error(t, err)
	o, err := telemetry.NewObserver(noop.NewMeterProvider().Meter("test"), tracenoop.NewTracerProvider().Tracer("test"))
	require.NoError(t, err)
	o.Observe(t.Context(), gopi.Event{Kind: gopi.ModelObserved, Attempted: true})
}

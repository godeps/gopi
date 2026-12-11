package durable

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/godeps/gopi"
	"github.com/stretchr/testify/require"
)

func TestBillingReceiptDeduplicatesUnknownCharge(t *testing.T) {
	ctx := t.Context()
	s, db, e := OpenSQLite(ctx, filepath.Join(t.TempDir(), "billing.db"))
	require.NoError(t, e)
	defer db.Close()
	run, e := s.Open(ctx, "run", Options{Binding: "fixture"})
	require.NoError(t, e)
	_, e = run.Model(ctx, 0, json.RawMessage("{}"), func(context.Context) (gopi.ModelStep, error) { return gopi.ModelStep{}, errors.New("connection lost") })
	require.ErrorIs(t, e, ErrUnknown)
	receipt := BillingReceipt{Provider: "fixture", Account: "opaque-account", ReceiptID: "charge1", RunID: "run", Step: 0, MicroUSD: 125, Evidence: "test-invoice-line"}
	require.NoError(t, s.RecordBillingReceipt(ctx, receipt))
	require.NoError(t, s.RecordBillingReceipt(ctx, receipt))
	changed := receipt
	changed.MicroUSD++
	require.ErrorIs(t, s.RecordBillingReceipt(ctx, changed), ErrChanged)
	receipts, e := s.BillingReceipts(ctx, "run")
	require.NoError(t, e)
	require.Equal(t, []BillingReceipt{receipt}, receipts)
	usage, e := s.ModelUsage(ctx, "run")
	require.NoError(t, e)
	require.Empty(t, usage)
	audit, e := s.AuditCharges(ctx, "run")
	require.NoError(t, e)
	require.Equal(t, 1, audit.ModelSteps)
	require.Equal(t, []int{0}, audit.UnknownModelSteps)
	require.Empty(t, audit.MissingReceipts)
	require.EqualValues(t, 125, audit.RecordedMicroUSD)
	require.Equal(t, 1, audit.ReceiptCount)
}

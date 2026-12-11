package durable

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/stretchr/testify/require"
)

func twoToolStep(t *testing.T) gopi.ModelStep {
	t.Helper()
	msg := gopi.Message{Role: gopi.RoleAssistant, ToolCalls: []gopi.ToolCall{
		{ID: "a", Function: gopi.Function{Name: "read", Arguments: `{"key":"a"}`}},
		{ID: "b", Function: gopi.Function{Name: "read", Arguments: `{"key":"b"}`}},
	}}
	raw, err := json.Marshal(msg)
	require.NoError(t, err)
	return gopi.ModelStep{Response: raw, Tools: []gopi.ToolIntent{{Name: "read", Args: json.RawMessage(`{"key":"a"}`)}, {Name: "read", Args: json.RawMessage(`{"key":"b"}`)}}}
}
func TestParallelReadReceiptsPreserveOrderAndReplay(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, db, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "parallel.db"))
	require.NoError(t, err)
	defer db.Close()
	entered := make(chan int, 2)
	release := make(chan struct{})
	var calls atomic.Int32
	opts := Options{Binding: "b", MaxParallel: 2, ParallelRead: func(context.Context, ToolRef, gopi.ToolIntent) (bool, error) { return true, nil }, Execute: func(ctx context.Context, ref ToolRef, _ gopi.ToolIntent) (gopi.ToolResult, error) {
		calls.Add(1)
		entered <- ref.Index
		select {
		case <-release:
		case <-ctx.Done():
			return gopi.ToolResult{}, ctx.Err()
		}
		if ref.Index == 0 {
			time.Sleep(30 * time.Millisecond)
		}
		return gopi.ToolResult{Content: []string{"first", "second"}[ref.Index]}, nil
	}}
	r, err := s.Open(ctx, "run", opts)
	require.NoError(t, err)
	step := twoToolStep(t)
	_, err = r.Model(ctx, 0, json.RawMessage("{}"), func(context.Context) (gopi.ModelStep, error) { return step, nil })
	require.NoError(t, err)
	type outcome struct {
		results []gopi.ToolResult
		applied bool
		err     error
	}
	done := make(chan outcome, 1)
	go func() { rs, ok, e := r.TryParallelTools(ctx, 0, 2); done <- outcome{rs, ok, e} }()
	for range 2 {
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal("read batch did not overlap")
		}
	}
	close(release)
	got := <-done
	require.NoError(t, got.err)
	require.True(t, got.applied)
	require.Equal(t, "first", got.results[0].Content)
	require.Equal(t, "second", got.results[1].Content)
	rs, ok, err := r.TryParallelTools(ctx, 0, 2)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, got.results, rs)
	require.EqualValues(t, 2, calls.Load())
}
func TestMixedBatchKeepsSerialOrder(t *testing.T) {
	ctx := t.Context()
	s, db, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "mixed.db"))
	require.NoError(t, err)
	defer db.Close()
	calls := 0
	r, err := s.Open(ctx, "run", Options{Binding: "b", MaxParallel: 2, ParallelRead: func(_ context.Context, ref ToolRef, _ gopi.ToolIntent) (bool, error) { return ref.Index == 0, nil }, Execute: func(context.Context, ToolRef, gopi.ToolIntent) (gopi.ToolResult, error) {
		calls++
		return gopi.ToolResult{Content: "ok"}, nil
	}})
	require.NoError(t, err)
	step := twoToolStep(t)
	_, err = r.Model(ctx, 0, json.RawMessage("{}"), func(context.Context) (gopi.ModelStep, error) { return step, nil })
	require.NoError(t, err)
	_, applied, err := r.TryParallelTools(ctx, 0, 2)
	require.NoError(t, err)
	require.False(t, applied)
	require.Zero(t, calls)
	_, err = r.Tool(ctx, 0, 1)
	require.ErrorIs(t, err, ErrOrder)
	_, err = r.Tool(ctx, 0, 0)
	require.NoError(t, err)
	_, err = r.Tool(ctx, 0, 1)
	require.NoError(t, err)
	require.Equal(t, 2, calls)
}

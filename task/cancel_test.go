package task_test

import (
	"context"
	"encoding/json"
	"iter"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
)

type streamFunc func(context.Context, ai.Request) iter.Seq2[ai.StreamEvent, error]

func (f streamFunc) Stream(c context.Context, r ai.Request) iter.Seq2[ai.StreamEvent, error] {
	return f(c, r)
}
func TestCancellationBarrierPreventsNewToolDispatch(t *testing.T) {
	ctx := t.Context()
	s, db, e := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "cancel.db"))
	require.NoError(t, e)
	defer db.Close()
	entered := make(chan struct{})
	release := make(chan struct{})
	var models, tools atomic.Int32
	source := streamFunc(func(ctx context.Context, _ ai.Request) iter.Seq2[ai.StreamEvent, error] {
		return func(yield func(ai.StreamEvent, error) bool) {
			models.Add(1)
			close(entered)
			select {
			case <-release:
			case <-ctx.Done():
				yield(ai.StreamEvent{}, ctx.Err())
				return
			}
			m := gopi.Message{Role: gopi.RoleAssistant, ToolCalls: []gopi.ToolCall{{ID: "write", Function: gopi.Function{Name: "write", Arguments: "{}"}}}}
			yield(ai.StreamEvent{Type: ai.Done, Final: &m}, nil)
		}
	})
	_, e = task.SubmitAgent(ctx, s, durable.TaskSpec{ID: "job", Binding: "b", Version: "v1"}, gopi.Request{Tools: []gopi.Tool{{Name: "write", InputSchema: json.RawMessage(`{"type":"object"}`)}}})
	require.NoError(t, e)
	worker, e := task.New(task.Config{Store: s, WorkerID: "w", Version: "v1", LeaseTTL: 10 * time.Second, Factory: func(context.Context, durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Source: source})
		return r, durable.Options{Binding: "b", Execute: func(context.Context, durable.ToolRef, gopi.ToolIntent) (gopi.ToolResult, error) {
			tools.Add(1)
			return gopi.ToolResult{Content: "done"}, nil
		}}, e
	}})
	require.NoError(t, e)
	type result struct {
		out task.Outcome
		err error
	}
	done := make(chan result, 1)
	go func() { o, e := worker.RunTask(ctx, "job"); done <- result{o, e} }()
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not start")
	}
	state, e := s.RequestCancellation(ctx, "job")
	require.NoError(t, e)
	require.Equal(t, durable.Running, state)
	close(release)
	r := <-done
	require.ErrorIs(t, r.err, durable.ErrCancellationRequested)
	require.Equal(t, durable.Cancelled, r.out.State)
	require.EqualValues(t, 1, models.Load())
	require.Zero(t, tools.Load())
	tsk, e := s.GetTask(ctx, "job")
	require.NoError(t, e)
	require.Equal(t, durable.Cancelled, tsk.State)
	state, e = s.RequestCancellation(ctx, "job")
	require.NoError(t, e)
	require.Equal(t, durable.Cancelled, state)
}

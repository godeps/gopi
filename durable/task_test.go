package durable

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/stretchr/testify/require"
)

func taskSpec(id, parent string) TaskSpec {
	return TaskSpec{ID: id, ParentID: parent, Binding: "fixture-binding", Version: "v1", Request: json.RawMessage(`{"input":"test"}`)}
}
func TestTaskSignalSleepChildAndReplay(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "task.db")
	s, db, err := OpenSQLite(ctx, path)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	task, err := s.SubmitTask(ctx, taskSpec("parent", ""))
	require.NoError(t, err)
	require.Equal(t, Queued, task.State)
	_, err = s.SubmitTask(ctx, taskSpec("parent", ""))
	require.NoError(t, err)
	changed := taskSpec("parent", "")
	changed.Request = json.RawMessage(`{"input":"other"}`)
	_, err = s.SubmitTask(ctx, changed)
	require.ErrorIs(t, err, ErrChanged)
	_, _, err = s.ClaimTask(ctx, "worker", "wrong-version", time.Second)
	require.ErrorIs(t, err, ErrNoTask)
	_, lease, err := s.ClaimTask(ctx, "worker", "v1", time.Second)
	require.NoError(t, err)
	_, err = s.Open(ctx, "parent", Options{Binding: "fixture-binding"})
	require.ErrorIs(t, err, ErrTaskLeaseRequired)
	_, ready, err := s.ReceiveSignal(ctx, lease, "approval-1", "approval")
	require.NoError(t, err)
	require.False(t, ready)
	require.ErrorIs(t, s.RenewTask(ctx, lease, time.Second), ErrLeaseLost)
	require.NoError(t, db.Close())
	s, db, err = OpenSQLite(ctx, path)
	require.NoError(t, err)
	require.NoError(t, s.SignalTask(ctx, "parent", "event-1", "approval", json.RawMessage(`{"approved":true}`)))
	require.NoError(t, s.SignalTask(ctx, "parent", "event-1", "approval", json.RawMessage(`{"approved":true}`)))
	require.ErrorIs(t, s.SignalTask(ctx, "parent", "event-1", "approval", json.RawMessage(`false`)), ErrChanged)
	_, next, err := s.ClaimTask(ctx, "worker2", "v1", time.Second)
	require.NoError(t, err)
	require.Greater(t, next.Epoch, lease.Epoch)
	payload, ready, err := s.ReceiveSignal(ctx, next, "approval-1", "approval")
	require.NoError(t, err)
	require.True(t, ready)
	require.JSONEq(t, `{"approved":true}`, string(payload))
	payload, ready, err = s.ReceiveSignal(ctx, next, "approval-1", "approval")
	require.NoError(t, err)
	require.True(t, ready)
	require.JSONEq(t, `{"approved":true}`, string(payload))
	_, _, err = s.ReceiveSignal(ctx, next, "approval-1", "different")
	require.ErrorIs(t, err, ErrChanged)
	_, err = s.SubmitTask(ctx, taskSpec("child", "parent"))
	require.NoError(t, err)
	_, ready, err = s.WaitChild(ctx, next, "child")
	require.NoError(t, err)
	require.False(t, ready)
	child, childLease, err := s.ClaimTask(ctx, "child-worker", "v1", time.Second)
	require.NoError(t, err)
	require.Equal(t, "child", child.ID)
	require.NoError(t, s.FinishTask(ctx, childLease, Succeeded, json.RawMessage(`"result"`)))
	parent, next, err := s.ClaimTask(ctx, "parent-worker", "v1", time.Second)
	require.NoError(t, err)
	require.Equal(t, "parent", parent.ID)
	child, ready, err = s.WaitChild(ctx, next, "child")
	require.NoError(t, err)
	require.True(t, ready)
	require.Equal(t, Succeeded, child.State)
	require.JSONEq(t, `"result"`, string(child.Result))
	elapsed, err := s.SleepTask(ctx, next, time.Now().Add(-time.Second))
	require.NoError(t, err)
	require.True(t, elapsed)
	elapsed, err = s.SleepTask(ctx, next, time.Now().Add(40*time.Millisecond))
	require.NoError(t, err)
	require.False(t, elapsed)
	require.Eventually(t, func() bool {
		_, l, e := s.ClaimTask(ctx, "final-worker", "v1", time.Second)
		if e == nil {
			next = l
			return true
		}
		return false
	}, 2*time.Second, 10*time.Millisecond)
	require.NoError(t, s.FinishTask(ctx, next, Succeeded, json.RawMessage(`{"done":true}`)))
	final, err := s.GetTask(ctx, "parent")
	require.NoError(t, err)
	require.Equal(t, Succeeded, final.State)
	events, err := s.TaskEvents(ctx, "parent", 0, 100)
	require.NoError(t, err)
	require.Greater(t, len(events), 8)
	for i, e := range events {
		require.EqualValues(t, i+1, e.Sequence)
	}
	children, err := s.Children(ctx, "parent")
	require.NoError(t, err)
	require.Len(t, children, 1)
}
func TestTaskExpiredLeaseFencesCheckpointsAndReconciles(t *testing.T) {
	ctx := t.Context()
	s, db, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "fence.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = s.SubmitTask(ctx, taskSpec("job", ""))
	require.NoError(t, err)
	_, first, err := s.ClaimTask(ctx, "old", "v1", 30*time.Second)
	require.NoError(t, err)
	var dispatch atomic.Int32
	opts := Options{Binding: "fixture-binding", Execute: func(context.Context, ToolRef, gopi.ToolIntent) (gopi.ToolResult, error) {
		dispatch.Add(1)
		return gopi.ToolResult{}, errors.New("response lost")
	}}
	r, err := s.OpenTaskRun(ctx, first, opts)
	require.NoError(t, err)
	msg := gopi.Message{Role: gopi.RoleAssistant, ToolCalls: []gopi.ToolCall{{ID: "call", Function: gopi.Function{Name: "write", Arguments: "{}"}}}}
	raw, err := json.Marshal(msg)
	require.NoError(t, err)
	gen := func(context.Context) (gopi.ModelStep, error) {
		return gopi.ModelStep{Response: raw, Tools: []gopi.ToolIntent{{Name: "write", Args: json.RawMessage("{}")}}}, nil
	}
	_, err = r.Model(ctx, 0, json.RawMessage("{}"), gen)
	require.NoError(t, err)
	_, err = r.Tool(ctx, 0, 0)
	require.ErrorIs(t, err, ErrUnknown)
	require.EqualValues(t, 1, dispatch.Load())
	require.ErrorIs(t, s.FinishTask(ctx, first, Succeeded, nil), ErrUnknown)
	// Inject the expiry only after the uncertain tool dispatch has settled
	// into its pending receipt state. Avoid scheduling-sensitive short TTLs.
	_, err = db.ExecContext(ctx, "UPDATE gopi_tasks SET lease_until=0 WHERE id=?", first.TaskID)
	require.NoError(t, err)
	_, second, err := s.ClaimTask(ctx, "new", "v1", 30*time.Second)
	require.NoError(t, err)
	require.ErrorIs(t, s.RenewTask(ctx, first, time.Second), ErrLeaseLost)
	_, err = r.Tool(ctx, 0, 0)
	require.ErrorIs(t, err, ErrLeaseLost)
	opts.ReconcileTool = func(context.Context, ToolRef, gopi.ToolIntent) (gopi.ToolResult, bool, error) {
		return gopi.ToolResult{Content: "verified"}, true, nil
	}
	recovered, err := s.OpenTaskRun(ctx, second, opts)
	require.NoError(t, err)
	result, err := recovered.Tool(ctx, 0, 0)
	require.NoError(t, err)
	require.Equal(t, "verified", result.Content)
	require.EqualValues(t, 1, dispatch.Load())
	require.NoError(t, s.FinishTask(ctx, second, Succeeded, json.RawMessage(`"ok"`)))
	require.ErrorIs(t, s.FinishTask(ctx, first, Failed, nil), ErrLeaseLost)
}
func TestTaskClaimsOnlyOneWorker(t *testing.T) {
	ctx := t.Context()
	s, db, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "claim.db"))
	require.NoError(t, err)
	defer db.Close()
	_, err = s.SubmitTask(ctx, taskSpec("task", ""))
	require.NoError(t, err)
	var claimed atomic.Int32
	var wg sync.WaitGroup
	for _, worker := range []string{"a", "b", "c", "d"} {
		wg.Go(func() {
			_, _, err := s.ClaimTask(ctx, worker, "v1", time.Second)
			if err == nil {
				claimed.Add(1)
			} else if !errors.Is(err, ErrNoTask) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, claimed.Load())
}

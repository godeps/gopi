package temporal

import (
	"context"
	"fmt"
	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkflowClaimsExactTaskAndReplay(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	ctx := t.Context()
	store, db, err := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "temporal.db"))
	require.NoError(t, err)
	defer db.Close()
	for _, id := range []string{"other", "target"} {
		_, err = task.SubmitAgent(ctx, store, durable.TaskSpec{ID: id, Version: "v1", Binding: "fixture"}, gopi.Request{})
		require.NoError(t, err)
	}
	w, err := task.New(task.Config{Store: store, WorkerID: "temporal", Version: "v1", LeaseTTL: time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: server.URL}})
		return r, durable.Options{Binding: t.Binding}, e
	}})
	require.NoError(t, err)
	a := &Activities{Store: store, Resolve: func(context.Context, string) (*task.Worker, error) { return w, nil }}
	var suite testsuite.WorkflowTestSuite
	env := suite.NewTestWorkflowEnvironment()
	env.RegisterWorkflowWithOptions(Workflow, workflow.RegisterOptions{Name: WorkflowName})
	env.RegisterActivityWithOptions(a.Advance, activity.RegisterOptions{Name: ActivityName})
	ref := Ref{ID: "target", Version: "v1"}
	env.ExecuteWorkflow(WorkflowName, Input{Ref: ref, PollInterval: time.Second})
	require.NoError(t, env.GetWorkflowError())
	var got Status
	require.NoError(t, env.GetWorkflowResult(&got))
	require.Equal(t, durable.Succeeded, got.State)
	other, err := store.GetTask(ctx, "other")
	require.NoError(t, err)
	require.Equal(t, durable.Queued, other.State)
	again, err := a.Advance(ctx, ref)
	require.NoError(t, err)
	require.Equal(t, durable.Succeeded, again.State)
	require.EqualValues(t, 1, calls.Load())
	_, err = a.Advance(ctx, Ref{ID: "target", Version: "wrong"})
	require.ErrorIs(t, err, durable.ErrChanged)
}

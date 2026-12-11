package task_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
)

func TestWorkerCompletesPinnedTaskAndStoresResult(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	s, db, err := durable.OpenSQLite(t.Context(), filepath.Join(t.TempDir(), "worker.db"))
	require.NoError(t, err)
	defer db.Close()
	spec := durable.TaskSpec{ID: "agent-task", Version: "v1", Binding: "fixture"}
	_, err = task.SubmitAgent(t.Context(), s, spec, gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "hello"}}})
	require.NoError(t, err)
	w, err := task.New(task.Config{Store: s, WorkerID: "worker", Version: "v1", LeaseTTL: time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: server.URL}})
		return r, durable.Options{Binding: t.Binding, ParentID: t.ParentID}, e
	}})
	require.NoError(t, err)
	out, err := w.RunOnce(t.Context())
	require.NoError(t, err)
	require.Equal(t, durable.Succeeded, out.State)
	require.Equal(t, "done", out.Result.Final.Content)
	saved, err := s.GetTask(t.Context(), spec.ID)
	require.NoError(t, err)
	require.Equal(t, durable.Succeeded, saved.State)
	var result gopi.Result
	require.NoError(t, json.Unmarshal(saved.Result, &result))
	require.Equal(t, "done", result.Final.Content)
	_, err = w.RunOnce(t.Context())
	require.ErrorIs(t, err, durable.ErrNoTask)
	require.EqualValues(t, 1, calls.Load())
}
func TestWorkerBlocksUnknownAndResumesWithoutRedispatch(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(503) }))
	defer server.Close()
	s, db, err := durable.OpenSQLite(t.Context(), filepath.Join(t.TempDir(), "worker.db"))
	require.NoError(t, err)
	defer db.Close()
	spec := durable.TaskSpec{ID: "recover", Version: "v1", Binding: "fixture"}
	_, err = task.SubmitAgent(t.Context(), s, spec, gopi.Request{})
	require.NoError(t, err)
	reconcile := false
	w, err := task.New(task.Config{Store: s, WorkerID: "worker", Version: "v1", LeaseTTL: time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: server.URL}})
		o := durable.Options{Binding: t.Binding}
		if reconcile {
			o.ReconcileModel = func(context.Context, string, int, json.RawMessage) (gopi.ModelStep, bool, error) {
				raw, _ := json.Marshal(gopi.Message{Role: gopi.RoleAssistant, Content: "recovered"})
				return gopi.ModelStep{Response: raw}, true, nil
			}
		}
		return r, o, e
	}})
	require.NoError(t, err)
	out, err := w.RunOnce(t.Context())
	require.ErrorIs(t, err, durable.ErrUnknown)
	require.Equal(t, durable.Blocked, out.State)
	_, err = w.RunOnce(t.Context())
	require.ErrorIs(t, err, durable.ErrNoTask)
	reconcile = true
	require.NoError(t, s.ResumeTask(t.Context(), spec.ID))
	out, err = w.RunOnce(t.Context())
	require.NoError(t, err)
	require.Equal(t, "recovered", out.Result.Final.Content)
	require.EqualValues(t, 1, calls.Load())
}

func TestServePoolRunsIndependentTasksAndStops(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	s, db, err := durable.OpenSQLite(t.Context(), filepath.Join(t.TempDir(), "pool.db"))
	require.NoError(t, err)
	defer db.Close()
	for i := 0; i < 8; i++ {
		_, err = task.SubmitAgent(t.Context(), s, durable.TaskSpec{ID: fmt.Sprintf("task-%d", i), Binding: "fixture", Version: "pool-v1"}, gopi.Request{})
		require.NoError(t, err)
	}
	w, err := task.New(task.Config{Store: s, WorkerID: "pool", Version: "pool-v1", LeaseTTL: 2 * time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: server.URL}})
		return r, durable.Options{Binding: t.Binding}, e
	}})
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var completed atomic.Int32
	err = w.Serve(ctx, task.ServeOptions{Concurrency: 3, PollInterval: 10 * time.Millisecond, OnOutcome: func(o task.Outcome, e error) {
		if e != nil || o.State != durable.Succeeded {
			t.Errorf("unexpected task outcome %v %v", o.State, e)
			cancel()
			return
		}
		if completed.Add(1) == 8 {
			cancel()
		}
	}})
	require.ErrorIs(t, err, context.Canceled)
	require.EqualValues(t, 8, completed.Load())
	require.EqualValues(t, 8, calls.Load())
}

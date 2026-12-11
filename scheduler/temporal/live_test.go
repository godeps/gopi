package temporal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/subagent"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
	"go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/client"
	tw "go.temporal.io/sdk/worker"
)

// Run against an explicitly supplied disposable Temporal server.
func TestLiveTemporalDelegation(t *testing.T) {
	address := os.Getenv("GOPI_TEMPORAL_TEST_ADDRESS")
	if address == "" {
		t.Skip("disposable Temporal server not supplied")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	s, db, err := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "temporal.db"))
	require.NoError(t, err)
	defer db.Close()
	var parentCalls, childCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model    string
			Messages []struct{ Role, Content string }
		}
		if json.NewDecoder(r.Body).Decode(&body) != nil {
			http.Error(w, "bad", 400)
			return
		}
		if body.Model == "child" {
			childCalls.Add(1)
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"child answer"},"finish_reason":"stop"}]}`)
			return
		}
		call := func(id, name string, args map[string]string) {
			raw, _ := json.Marshal(args)
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]string{"name": name, "arguments": string(raw)}}}}, "finish_reason": "tool_calls"}}})
		}
		switch parentCalls.Add(1) {
		case 1:
			call("spawn", durable.SpawnChildTool, map[string]string{"objective": "research"})
		case 2:
			var receipt map[string]string
			if len(body.Messages) == 0 || json.Unmarshal([]byte(body.Messages[len(body.Messages)-1].Content), &receipt) != nil || receipt["child_id"] == "" {
				http.Error(w, "missing child", 400)
				return
			}
			call("wait", durable.WaitChildTool, map[string]string{"child_id": receipt["child_id"]})
		case 3:
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"parent done"},"finish_reason":"stop"}]}`)
		default:
			t.Error("duplicate parent model call")
			http.Error(w, "unexpected", 500)
		}
	}))
	defer srv.Close()
	ref := Ref{ID: "parent", Version: "v1"}
	_, err = task.SubmitAgent(ctx, s, durable.TaskSpec{ID: ref.ID, Version: ref.Version, Binding: "parent-binding"}, gopi.Request{Tools: subagent.Tools(), History: []gopi.Message{{Role: gopi.RoleUser, Content: "delegate"}}})
	require.NoError(t, err)
	gw, err := task.New(task.Config{Store: s, WorkerID: "live-temporal", Version: "v1", LeaseTTL: 10 * time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		model := "child"
		if t.ID == "parent" {
			model = "parent"
		}
		r, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: model, BaseURL: srv.URL}})
		o := durable.Options{Binding: t.Binding, ParentID: t.ParentID}
		if t.ID == "parent" {
			o.Delegation = &durable.DelegationPolicy{
				Allow: func(context.Context, durable.Lease, durable.ToolRef, gopi.ToolIntent) (bool, error) { return true, nil },
				Resolve: func(context.Context, durable.Lease, durable.ToolRef, gopi.ToolIntent) (durable.ChildSpec, error) {
					raw, _ := json.Marshal(gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "research"}}})
					return durable.ChildSpec{Version: "v1", Binding: "child-binding", Request: raw}, nil
				},
			}
		}
		return r, o, e
	}})
	require.NoError(t, err)
	var c client.Client
	require.Eventually(t, func() bool {
		dialCtx, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		c, err = client.DialContext(dialCtx, client.Options{HostPort: address, Namespace: "default"})
		if err != nil {
			return false
		}
		_, err = c.WorkflowService().DescribeNamespace(dialCtx, &workflowservice.DescribeNamespaceRequest{Namespace: "default"})
		if err != nil {
			c.Close()
			c = nil
			return false
		}
		return true
	}, 60*time.Second, 2*time.Second)
	defer c.Close()
	queue := fmt.Sprintf("gopi-live-%d", time.Now().UnixNano())
	w := tw.New(c, queue, tw.Options{})
	require.NoError(t, Register(w, &Activities{Store: s, Resolve: func(context.Context, string) (*task.Worker, error) { return gw, nil }}))
	require.NoError(t, w.Start())
	defer w.Stop()
	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{ID: queue, TaskQueue: queue}, WorkflowName, Input{Ref: ref, PollInterval: time.Second, ActivityTimeout: 20 * time.Second})
	require.NoError(t, err)
	var result Status
	require.NoError(t, run.Get(ctx, &result))
	require.Equal(t, durable.Succeeded, result.State)
	require.EqualValues(t, 3, parentCalls.Load())
	require.EqualValues(t, 1, childCalls.Load())
	children, err := s.Children(ctx, ref.ID)
	require.NoError(t, err)
	require.Len(t, children, 1)
	require.Equal(t, durable.Succeeded, children[0].State)
}

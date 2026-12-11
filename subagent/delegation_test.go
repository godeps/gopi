package subagent_test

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
	"github.com/godeps/gopi/subagent"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
)

func TestModelFacingChildSuspendsAndResumes(t *testing.T) {
	ctx := t.Context()
	s, db, err := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "delegation.db"))
	require.NoError(t, err)
	defer db.Close()
	var parentCalls, childCalls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
		n := parentCalls.Add(1)
		tool := func(id, name string, args any) {
			raw, _ := json.Marshal(args)
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": id, "type": "function", "function": map[string]string{"name": name, "arguments": string(raw)}}}}, "finish_reason": "tool_calls"}}})
		}
		switch n {
		case 1:
			tool("spawn", durable.SpawnChildTool, map[string]string{"objective": "research"})
		case 2:
			var receipt map[string]string
			if json.Unmarshal([]byte(body.Messages[len(body.Messages)-1].Content), &receipt) != nil {
				t.Error("missing spawn receipt")
				http.Error(w, "bad", 400)
				return
			}
			tool("wait", durable.WaitChildTool, map[string]string{"child_id": receipt["child_id"]})
		case 3:
			if !json.Valid([]byte(body.Messages[len(body.Messages)-1].Content)) {
				t.Error("missing child result")
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"parent done"},"finish_reason":"stop"}]}`)
		default:
			t.Error("duplicate parent model call")
			http.Error(w, "unexpected", 500)
		}
	}))
	defer server.Close()
	_, err = task.SubmitAgent(ctx, s, durable.TaskSpec{ID: "parent", Binding: "parent-binding", Version: "v1"}, gopi.Request{Tools: subagent.Tools(), History: []gopi.Message{{Role: gopi.RoleUser, Content: "delegate"}}})
	require.NoError(t, err)
	factory := func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		model := "child"
		if t.ID == "parent" {
			model = "parent"
		}
		runner, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: model, BaseURL: server.URL}})
		opts := durable.Options{Binding: t.Binding, ParentID: t.ParentID}
		if t.ID == "parent" {
			opts.Delegation = &durable.DelegationPolicy{Allow: func(context.Context, durable.Lease, durable.ToolRef, gopi.ToolIntent) (bool, error) { return true, nil }, Resolve: func(context.Context, durable.Lease, durable.ToolRef, gopi.ToolIntent) (durable.ChildSpec, error) {
				raw, _ := json.Marshal(gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "research"}}})
				return durable.ChildSpec{Binding: "child-binding", Version: "v1", Request: raw}, nil
			}}
		}
		return runner, opts, e
	}
	worker, err := task.New(task.Config{Store: s, WorkerID: "worker", Version: "v1", LeaseTTL: 2 * time.Second, Factory: factory})
	require.NoError(t, err)
	out, err := worker.RunOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, durable.Waiting, out.State)
	require.Equal(t, "parent", out.TaskID)
	children, err := s.Children(ctx, "parent")
	require.NoError(t, err)
	require.Len(t, children, 1)
	require.EqualValues(t, 2, parentCalls.Load())
	out, err = worker.RunOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, children[0].ID, out.TaskID)
	require.Equal(t, durable.Succeeded, out.State)
	out, err = worker.RunOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, "parent", out.TaskID)
	require.Equal(t, durable.Succeeded, out.State)
	require.Equal(t, "parent done", out.Result.Final.Content)
	require.EqualValues(t, 3, parentCalls.Load())
	require.EqualValues(t, 1, childCalls.Load())
	children, err = s.Children(ctx, "parent")
	require.NoError(t, err)
	require.Len(t, children, 1)
}

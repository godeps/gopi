// This offline example uses a loopback fixture, not a commercial model or an
// external tool. Replace the explicit model client and grant policy in real use.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
	"github.com/godeps/gopi/tools"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}
func run() error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request", 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == "tool" {
			_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]string{"role": "assistant", "content": req.Messages[len(req.Messages)-1].Content}, "finish_reason": "stop"}}})
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"echo-1","type":"function","function":{"name":"echo","arguments":"{\"text\":\"hello GoPi\"}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer srv.Close()
	dir, err := os.MkdirTemp("", "gopi-sdk-example-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	store, db, err := durable.OpenSQLite(ctx, filepath.Join(dir, "tasks.db"))
	if err != nil {
		return err
	}
	defer db.Close()
	registry, err := tools.New([]tools.Registration{{
		Definition: gopi.Tool{Name: "echo", Description: "Return the supplied text", InputSchema: json.RawMessage(`{"type":"object","properties":{"text":{"type":"string"}},"required":["text"],"additionalProperties":false}`)},
		Validate: func(raw json.RawMessage) error {
			var data map[string]string
			if json.Unmarshal(raw, &data) != nil || len(data) != 1 || data["text"] == "" {
				return errors.New("invalid echo arguments")
			}
			return nil
		},
		Invoke: func(_ context.Context, _ durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
			var data map[string]string
			err := json.Unmarshal(in.Args, &data)
			return gopi.ToolResult{Content: data["text"]}, err
		},
	}}, func(_ context.Context, _ durable.ToolRef, in gopi.ToolIntent) (bool, error) {
		return in.Name == "echo", nil
	})
	if err != nil {
		return err
	}
	spec := durable.TaskSpec{ID: "demo", Binding: "fixture-model-and-echo-grant-v1", Version: "example-v1"}
	_, err = task.SubmitAgent(ctx, store, spec, gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "Echo a greeting."}}, Tools: registry.Catalog()})
	if err != nil {
		return err
	}
	worker, err := task.New(task.Config{Store: store, WorkerID: "demo-worker", Version: spec.Version, LeaseTTL: time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: srv.URL}, HTTPClient: srv.Client()})
		return r, durable.Options{Binding: t.Binding, ParentID: t.ParentID, Execute: registry.Execute}, e
	}})
	if err != nil {
		return err
	}
	result, err := worker.RunOnce(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("task=%s state=%s answer=%q model_steps=%d tool_steps=%d\n", result.TaskID, result.State, result.Result.Final.Content, result.Result.ModelSteps, result.Result.ToolSteps)
	return nil
}

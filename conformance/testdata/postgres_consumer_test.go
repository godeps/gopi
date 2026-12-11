package consumer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/agent"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/mcp"
	"github.com/godeps/gopi/session"
	"github.com/godeps/gopi/skills"
	"github.com/godeps/gopi/task"
	"github.com/godeps/gopi/tools"
	_ "github.com/jackc/pgx/v5/stdlib"
)

// Compile these entrypoints from an independent module, not an internal
// package or a copied implementation.
var (
	_ = agent.New
	_ = ai.NewCatalog
	_ = mcp.NewHTTP
	_ = session.New
	_ = skills.Load
	_ = task.New
	_ = tools.New
)

func TestPostgresFencedTasks(t *testing.T) {
	dsn := os.Getenv("GOPI_POSTGRES_TEST_URL")
	if dsn == "" {
		t.Fatal("disposable PostgreSQL DSN required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db1, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db1.Close()
	db2, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer db2.Close()
	a, err := durable.New(ctx, db1, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	b, err := durable.New(ctx, db2, "postgres")
	if err != nil {
		t.Fatal(err)
	}
	spec := durable.TaskSpec{ID: "pg-parent", Version: "v1", Binding: "fixture", Request: json.RawMessage("{}")}
	if _, err = a.SubmitTask(ctx, spec); err != nil {
		t.Fatal(err)
	}
	type claim struct {
		task  durable.Task
		lease durable.Lease
		err   error
	}
	results := make(chan claim, 2)
	var wg sync.WaitGroup
	for i, s := range []*durable.Store{a, b} {
		wg.Go(func() {
			v, l, e := s.ClaimTask(ctx, []string{"a", "b"}[i], "v1", time.Second)
			results <- claim{v, l, e}
		})
	}
	wg.Wait()
	close(results)
	var lease durable.Lease
	winners := 0
	for c := range results {
		if c.err == nil {
			winners++
			lease = c.lease
		} else if !errors.Is(c.err, durable.ErrNoTask) {
			t.Fatal(c.err)
		}
	}
	if winners != 1 {
		t.Fatalf("claimed %d times", winners)
	}
	if _, ready, e := a.ReceiveSignal(ctx, lease, "read", "approve"); e != nil || ready {
		t.Fatalf("wait: %v %v", ready, e)
	}
	if err = b.SignalTask(ctx, spec.ID, "event", "approve", json.RawMessage("true")); err != nil {
		t.Fatal(err)
	}
	_, lease, err = a.ClaimTask(ctx, "new-owner", "v1", 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if raw, ready, e := a.ReceiveSignal(ctx, lease, "read", "approve"); e != nil || !ready || string(raw) != "true" {
		t.Fatalf("signal: %s %v %v", raw, ready, e)
	}
	child := durable.TaskSpec{ID: "pg-child", ParentID: spec.ID, Version: "v1", Binding: "child", Request: json.RawMessage("{}")}
	if _, err = b.SubmitTask(ctx, child); err != nil {
		t.Fatal(err)
	}
	if _, ready, e := a.WaitChild(ctx, lease, child.ID); e != nil || ready {
		t.Fatalf("child wait: %v %v", ready, e)
	}
	_, childLease, err := b.ClaimTask(ctx, "child-worker", "v1", time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.FinishTask(ctx, childLease, durable.Succeeded, json.RawMessage(`"child-result"`)); err != nil {
		t.Fatal(err)
	}
	_, old, err := a.ClaimTask(ctx, "old", "v1", 150*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	var dispatched atomic.Int32
	opts := durable.Options{Binding: "fixture", Execute: func(context.Context, durable.ToolRef, gopi.ToolIntent) (gopi.ToolResult, error) {
		dispatched.Add(1)
		return gopi.ToolResult{}, errors.New("lost response")
	}}
	r, err := a.OpenTaskRun(ctx, old, opts)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(gopi.Message{Role: gopi.RoleAssistant, ToolCalls: []gopi.ToolCall{{ID: "1", Function: gopi.Function{Name: "write", Arguments: "{}"}}}})
	if _, err = r.Model(ctx, 0, json.RawMessage("{}"), func(context.Context) (gopi.ModelStep, error) {
		return gopi.ModelStep{Response: raw, Tools: []gopi.ToolIntent{{Name: "write", Args: json.RawMessage("{}")}}}, nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Tool(ctx, 0, 0); !errors.Is(err, durable.ErrUnknown) {
		t.Fatal(err)
	}
	var next durable.Lease
	for i := 0; i < 50; i++ {
		_, next, err = b.ClaimTask(ctx, "takeover", "v1", 2*time.Second)
		if err == nil {
			break
		}
		if !errors.Is(err, durable.ErrNoTask) {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Tool(ctx, 0, 0); !errors.Is(err, durable.ErrLeaseLost) {
		t.Fatalf("stale worker not fenced: %v", err)
	}
	opts.ReconcileTool = func(context.Context, durable.ToolRef, gopi.ToolIntent) (gopi.ToolResult, bool, error) {
		return gopi.ToolResult{Content: "receipt"}, true, nil
	}
	recovered, err := b.OpenTaskRun(ctx, next, opts)
	if err != nil {
		t.Fatal(err)
	}
	if v, e := recovered.Tool(ctx, 0, 0); e != nil || v.Content != "receipt" || dispatched.Load() != 1 {
		t.Fatalf("effect %v %v calls=%d", v, e, dispatched.Load())
	}
	if err = b.FinishTask(ctx, next, durable.Succeeded, json.RawMessage(`"ok"`)); err != nil {
		t.Fatal(err)
	}
	events, err := a.TaskEvents(ctx, spec.ID, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	for i, e := range events {
		if e.Sequence != int64(i+1) {
			t.Fatal("event gap")
		}
	}
}

package consumer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"fmt"
	"github.com/godeps/gopi"
	"github.com/godeps/gopi/agent"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/codemode"
	"github.com/godeps/gopi/conversation"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/extension"
	"github.com/godeps/gopi/mcp"
	"github.com/godeps/gopi/scheduler/temporal"
	"github.com/godeps/gopi/session"
	"github.com/godeps/gopi/skills"
	"github.com/godeps/gopi/subagent"
	"github.com/godeps/gopi/task"
	"github.com/godeps/gopi/telemetry"
	"github.com/godeps/gopi/tools"
	_ "github.com/jackc/pgx/v5/stdlib"
	"net/http"
	"net/http/httptest"
)

// Compile these entrypoints from an independent module, not an internal
// package or a copied implementation.
var (
	_ = agent.New
	_ = ai.NewCatalog
	_ = conversation.New
	_ = subagent.New
	_ = mcp.NewHTTP
	_ = mcp.NewStdio
	_ = extension.AttachPXB
	_ = codemode.Run
	_ = temporal.Register
	_ = telemetry.Cost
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
	_, old, err := a.ClaimTask(ctx, "old", "v1", 30*time.Second)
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
	if _, e := db1.ExecContext(ctx, "UPDATE gopi_tasks SET lease_until=0 WHERE id=$1", old.TaskID); e != nil {
		t.Fatal(e)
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

func TestPostgresConversationOrdering(t *testing.T) {
	dsn := os.Getenv("GOPI_POSTGRES_TEST_URL")
	if dsn == "" {
		t.Fatal("disposable DSN required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db1, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db1.Close()
	db2, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db2.Close()
	a, e := durable.New(ctx, db1, "postgres")
	if e != nil {
		t.Fatal(e)
	}
	b, e := durable.New(ctx, db2, "postgres")
	if e != nil {
		t.Fatal(e)
	}
	c, e := conversation.New(ctx, a, durable.ConversationSpec{ID: "pg-thread", Binding: "b", Version: "conversation-v1"})
	if e != nil {
		t.Fatal(e)
	}
	d, e := conversation.Open(ctx, b, c.ID())
	if e != nil {
		t.Fatal(e)
	}
	first, e := c.Prompt(ctx, "1", gopi.Message{Role: gopi.RoleUser, Content: "first"})
	if e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 2; i <= 6; i++ {
		wg.Go(func() {
			id := fmt.Sprint(i)
			turn, e := d.FollowUp(ctx, id, gopi.Message{Role: gopi.RoleUser, Content: "input-" + id})
			if e != nil || turn.State != "pending" {
				t.Errorf("enqueue %v %v", turn, e)
			}
		})
	}
	wg.Wait()
	turns, e := c.Turns(ctx, 0, 20)
	if e != nil || len(turns) != 6 {
		t.Fatalf("turns %v %v", len(turns), e)
	}
	for i, turn := range turns {
		if turn.Sequence != int64(i+1) {
			t.Fatal("non-contiguous inbox")
		}
	}
	// Hold the original claim to prove the second pool cannot overtake it.
	task0, lease, e := a.ClaimTask(ctx, "first", "conversation-v1", time.Second)
	if e != nil || task0.ID != first.TaskID {
		t.Fatal("wrong first task", e)
	}
	if _, _, e = b.ClaimTask(ctx, "other", "conversation-v1", time.Second); !errors.Is(e, durable.ErrNoTask) {
		t.Fatal("overtaking", e)
	}
	// Commit a real loop result from an immutable request without an external model.
	var req gopi.Request
	if e = json.Unmarshal(task0.Request, &req); e != nil {
		t.Fatal(e)
	}
	cp, e := a.OpenTaskRun(ctx, lease, durable.Options{Binding: task0.Binding})
	if e != nil {
		t.Fatal(e)
	}
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []struct{ Role, Content string }
		}
		if e := json.NewDecoder(r.Body).Decode(&in); e != nil {
			http.Error(w, "invalid", 400)
			return
		}
		n := calls.Add(1)
		// Each new prompt must see every earlier committed user/assistant pair.
		if len(in.Messages) != int(2*n-1) {
			t.Errorf("context length=%d on call %d", len(in.Messages), n)
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"answer-%d"},"finish_reason":"stop"}]}`, n)
	}))
	defer srv.Close()
	runner, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: srv.URL}})
	if e != nil {
		t.Fatal(e)
	}
	result, e := runner.RunDetailed(ctx, req, cp)
	if e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(result)
	if e = a.FinishTask(ctx, lease, durable.Succeeded, raw); e != nil {
		t.Fatal(e)
	}
	w, e := task.New(task.Config{Store: b, WorkerID: "pool", Version: "conversation-v1", LeaseTTL: 2 * time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		return runner, durable.Options{Binding: t.Binding}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	for i := 1; i < len(turns); i++ {
		out, e := w.RunOnce(ctx)
		if e != nil || out.TaskID != turns[i].TaskID {
			t.Fatalf("ordering %v %v", out.TaskID, e)
		}
	}
	st, e := c.State(ctx)
	if e != nil || len(st.Context.History) != 12 || st.ActiveTask != "" || calls.Load() != 6 {
		t.Fatalf("state %v %v", st, e)
	}
	change, e := b.CompactConversation(ctx, c.ID(), durable.ContextCompaction{ID: "compact-1", Expected: durable.ContextDigest(st), Cut: 2, Summary: "first completed turn"})
	if e != nil || change.Revision != 1 {
		t.Fatalf("compaction %v %v", change, e)
	}
	if _, e = a.SwitchConversationModel(ctx, c.ID(), durable.ModelSwitch{ID: "stale", Expected: durable.ContextDigest(st), Binding: "new", Version: "v2"}); !errors.Is(e, durable.ErrChanged) {
		t.Fatalf("stale context %v", e)
	}
	st, e = a.GetConversation(ctx, c.ID())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = b.SwitchConversationModel(ctx, c.ID(), durable.ModelSwitch{ID: "switch-1", Expected: durable.ContextDigest(st), Binding: "new", Version: "v2"}); e != nil {
		t.Fatal(e)
	}
	full, e := a.ConversationHistory(ctx, c.ID())
	if e != nil || len(full) != 12 {
		t.Fatalf("original transcript %d %v", len(full), e)
	}

}

// TestPostgresProcessCrashAfterExternalEffect uses a genuine process exit
// between an external write and its GoPi receipt. The external effect table
// is a disposable stand-in for an operation-ID-aware external service.
func TestPostgresProcessCrashAfterExternalEffect(t *testing.T) {
	dsn := os.Getenv("GOPI_POSTGRES_TEST_URL")
	if dsn == "" {
		t.Fatal("disposable PostgreSQL DSN required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	db, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	s, e := durable.New(ctx, db, "postgres")
	if e != nil {
		t.Fatal(e)
	}
	const id = "pg-process-crash"
	message := gopi.Message{Role: gopi.RoleAssistant, ToolCalls: []gopi.ToolCall{{ID: "write", Function: gopi.Function{Name: "write", Arguments: "{}"}}}}
	raw, e := json.Marshal(message)
	if e != nil {
		t.Fatal(e)
	}
	step := gopi.ModelStep{Response: raw, Tools: []gopi.ToolIntent{{Name: "write", Args: json.RawMessage("{}")}}}
	if os.Getenv("GOPI_TEST_EFFECT_CHILD") == "1" {
		_, l, e := s.ClaimTaskID(ctx, id, "crash-process", "crash-v1", 2*time.Second)
		if e != nil {
			t.Fatal(e)
		}
		cp, e := s.OpenTaskRun(ctx, l, durable.Options{Binding: "crash-binding", Execute: func(ctx context.Context, ref durable.ToolRef, _ gopi.ToolIntent) (gopi.ToolResult, error) {
			// Independent connection and commit, not part of the checkpoint tx.
			if _, e := db.ExecContext(ctx, "INSERT INTO gopi_test_effects(operation_id,result) VALUES($1,$2)", ref.OperationID, "effect done"); e != nil {
				return gopi.ToolResult{}, e
			}
			os.Exit(17)
			return gopi.ToolResult{}, errors.New("unreachable")
		}})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = cp.Model(ctx, 0, json.RawMessage("{}"), func(context.Context) (gopi.ModelStep, error) { return step, nil }); e != nil {
			t.Fatal(e)
		}
		if _, e = cp.Tool(ctx, 0, 0); e != nil {
			t.Fatal(e)
		}
		t.Fatal("expected child exit")
	}
	if _, e = db.ExecContext(ctx, "CREATE TABLE gopi_test_effects(operation_id TEXT PRIMARY KEY,result TEXT NOT NULL)"); e != nil {
		t.Fatal(e)
	}
	if _, e = s.SubmitTask(ctx, durable.TaskSpec{ID: id, Binding: "crash-binding", Version: "crash-v1", Request: json.RawMessage("{}")}); e != nil {
		t.Fatal(e)
	}
	executable, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestPostgresProcessCrashAfterExternalEffect$")
	cmd.Env = append(os.Environ(), "GOPI_TEST_EFFECT_CHILD=1")
	output, e := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(e, &exit) || exit.ExitCode() != 17 {
		t.Fatalf("unexpected child exit: %v %s", e, output)
	}
	// Independently reopen SQL to simulate a replacement worker. Request
	// cancellation before the old lease expires: unresolved effects must
	// still be reconciled before a terminal cancelled state is allowed.
	b, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	other, e := durable.New(ctx, b, "postgres")
	if e != nil {
		t.Fatal(e)
	}
	if st, e := other.RequestCancellation(ctx, id); e != nil || st != durable.Running {
		t.Fatalf("barrier: %v %v", st, e)
	}
	var l durable.Lease
	for i := 0; i < 150; i++ {
		_, l, e = other.ClaimTaskID(ctx, id, "replacement", "crash-v1", 5*time.Second)
		if e == nil {
			break
		}
		if !errors.Is(e, durable.ErrNoTask) {
			t.Fatal(e)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if e != nil {
		t.Fatal(e)
	}
	if e = other.FinishTask(ctx, l, durable.Cancelled, nil); !errors.Is(e, durable.ErrUnknown) {
		t.Fatalf("unknown cancellation accepted: %v", e)
	}
	cp, e := other.OpenTaskRun(ctx, l, durable.Options{Binding: "crash-binding", Execute: func(context.Context, durable.ToolRef, gopi.ToolIntent) (gopi.ToolResult, error) {
		t.Error("duplicate dispatch")
		return gopi.ToolResult{}, errors.New("duplicate")
	}, ReconcileTool: func(ctx context.Context, ref durable.ToolRef, _ gopi.ToolIntent) (gopi.ToolResult, bool, error) {
		var result string
		e := b.QueryRowContext(ctx, "SELECT result FROM gopi_test_effects WHERE operation_id=$1", ref.OperationID).Scan(&result)
		if errors.Is(e, sql.ErrNoRows) {
			return gopi.ToolResult{}, false, nil
		}
		return gopi.ToolResult{Content: result}, e == nil, e
	}})
	if e != nil {
		t.Fatal(e)
	}
	if r, e := cp.Tool(ctx, 0, 0); e != nil || r.Content != "effect done" {
		t.Fatalf("receipt %v %v", r, e)
	}
	if _, e = cp.Model(ctx, 1, json.RawMessage("{}"), func(context.Context) (gopi.ModelStep, error) {
		t.Error("unexpected new model dispatch")
		return step, nil
	}); !errors.Is(e, durable.ErrCancellationRequested) {
		t.Fatalf("cancel barrier %v", e)
	}
	if e = other.FinishTask(ctx, l, durable.Cancelled, nil); e != nil {
		t.Fatal(e)
	}
	var n int
	if e = b.QueryRowContext(ctx, "SELECT count(*) FROM gopi_test_effects").Scan(&n); e != nil || n != 1 {
		t.Fatalf("external count %d %v", n, e)
	}
	events, e := other.TaskEvents(ctx, id, 0, 100)
	if e != nil {
		t.Fatal(e)
	}
	for i, v := range events {
		if v.Sequence != int64(i+1) {
			t.Fatal("event gap")
		}
	}
}

// Simultaneous first-start migration from independent pools, then imported
// conversation idempotency and receipt audit on the shared database.
func TestPostgresConcurrentInitAndImport(t *testing.T) {
	dsn := os.Getenv("GOPI_POSTGRES_TEST_URL")
	if dsn == "" {
		t.Fatal("disposable DSN required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	a, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	b, e := sql.Open("pgx", dsn)
	if e != nil {
		t.Fatal(e)
	}
	defer b.Close()
	// Use an isolated schema so this is actually a first-start test.
	for _, db := range []*sql.DB{a, b} {
		db.SetMaxOpenConns(1)
	}
	if _, e = a.ExecContext(ctx, "CREATE SCHEMA gopi_init_test"); e != nil {
		t.Fatal(e)
	}
	defer a.ExecContext(context.Background(), "DROP SCHEMA gopi_init_test CASCADE")
	for _, db := range []*sql.DB{a, b} {
		if _, e = db.ExecContext(ctx, "SET search_path TO gopi_init_test"); e != nil {
			t.Fatal(e)
		}
	}
	type result struct {
		s *durable.Store
		e error
	}
	results := make(chan result, 2)
	for _, db := range []*sql.DB{a, b} {
		go func() { s, e := durable.New(ctx, db, "postgres"); results <- result{s, e} }()
	}
	r1, r2 := <-results, <-results
	if r1.e != nil || r2.e != nil {
		t.Fatalf("concurrent init %v %v", r1.e, r2.e)
	}
	history := []gopi.Message{{Role: gopi.RoleUser, Content: "old"}, {Role: gopi.RoleAssistant, Content: "answer"}}
	spec := durable.ImportedConversation{Spec: durable.ConversationSpec{ID: "migrated", Binding: "b", Version: "v1", Initial: gopi.Request{History: history}}, SourceID: "legacy", LeafID: "leaf", SourceDigest: strings.Repeat("a", 64), ContextHistory: history}
	c, e := r1.s.ImportConversation(ctx, spec)
	if e != nil {
		t.Fatal(e)
	}
	d, e := r2.s.ImportConversation(ctx, spec)
	if e != nil || d.ID != c.ID {
		t.Fatalf("repeat import: %v", e)
	}
	original, e := r2.s.ConversationHistory(ctx, c.ID)
	if e != nil || len(original) != 2 {
		t.Fatalf("history %v %v", len(original), e)
	}
	spec.SourceDigest = strings.Repeat("b", 64)
	if _, e = r1.s.ImportConversation(ctx, spec); !errors.Is(e, durable.ErrChanged) {
		t.Fatalf("changed import accepted %v", e)
	}
}

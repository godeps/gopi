package durable

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/godeps/gopi"
)

func toolStep(t *testing.T) gopi.ModelStep {
	raw, err := json.Marshal(gopi.Message{Role: gopi.RoleAssistant, ToolCalls: []gopi.ToolCall{{ID: "call1", Function: gopi.Function{Name: "save", Arguments: "{}"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return gopi.ModelStep{Response: raw, Tools: []gopi.ToolIntent{{Name: "save", Args: json.RawMessage("{}")}}}
}
func TestRestartAndReconcile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "run.sqlite")
	ctx := t.Context()
	s, db, err := OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	calls, models := 0, 0
	executed := false
	opt := Options{Binding: "model-v1", Execute: func(context.Context, ToolRef, gopi.ToolIntent) (gopi.ToolResult, error) {
		calls++
		executed = true
		return gopi.ToolResult{}, errors.New("connection lost after remote commit")
	}}
	r, err := s.Open(ctx, "run-1", opt)
	if err != nil {
		t.Fatal(err)
	}
	gen := func(context.Context) (gopi.ModelStep, error) { models++; return toolStep(t), nil }
	if _, err = r.Model(ctx, 0, json.RawMessage("{}"), gen); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Tool(ctx, 0, 0); !errors.Is(err, ErrUnknown) {
		t.Fatalf("want unknown: %v", err)
	}
	db.Close()
	s, db, err = OpenSQLite(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err = s.Open(ctx, "run-1", opt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.Model(ctx, 0, json.RawMessage("{}"), gen); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Tool(ctx, 0, 0); !errors.Is(err, ErrUnknown) {
		t.Fatalf("want unknown: %v", err)
	}
	if models != 1 || calls != 1 {
		t.Fatalf("duplicate effect %d %d", models, calls)
	}
	opt.ReconcileTool = func(_ context.Context, ref ToolRef, in gopi.ToolIntent) (gopi.ToolResult, bool, error) {
		if ref.OperationID == "" || in.Name != "save" {
			t.Fatal("invalid reconciliation identity")
		}
		return gopi.ToolResult{Content: "receipt"}, executed, nil
	}
	r, err = s.Open(ctx, "run-1", opt)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		v, e := r.Tool(ctx, 0, 0)
		if e != nil || v.Content != "receipt" {
			t.Fatalf("receipt %v %v", v, e)
		}
	}
	if calls != 1 {
		t.Fatal("duplicate effect")
	}
	if _, err = s.Open(ctx, "run-1", Options{Binding: "other"}); !errors.Is(err, ErrChanged) {
		t.Fatal("changed binding accepted")
	}
	if _, err = r.Model(ctx, 0, json.RawMessage("{\"different\":true}"), gen); !errors.Is(err, ErrChanged) {
		t.Fatal("changed request accepted")
	}
}
func TestDurableSteering(t *testing.T) {
	s, db, err := OpenSQLite(t.Context(), filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	r, err := s.Open(t.Context(), "run", Options{Binding: "model"})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.EnqueueSteering(t.Context(), "001", "first"); err != nil {
		t.Fatal(err)
	}
	a, err := r.Steering(t.Context(), 1)
	if err != nil || len(a) != 1 || a[0] != "first" {
		t.Fatal(a, err)
	}
	if err = r.EnqueueSteering(t.Context(), "002", "second"); err != nil {
		t.Fatal(err)
	}
	a, err = r.Steering(t.Context(), 1)
	if err != nil || len(a) != 1 || a[0] != "first" {
		t.Fatal(a, err)
	}
	a, err = r.Steering(t.Context(), 2)
	if err != nil || len(a) != 1 || a[0] != "second" {
		t.Fatal(a, err)
	}
}

func TestRejectMismatchedIntentBeforeDispatch(t *testing.T) {
	ctx := t.Context()
	s, db, err := OpenSQLite(ctx, filepath.Join(t.TempDir(), "intent.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	calls := 0
	opts := Options{Binding: "model", Execute: func(context.Context, ToolRef, gopi.ToolIntent) (gopi.ToolResult, error) {
		calls++
		return gopi.ToolResult{Content: "done"}, nil
	}}
	run, err := s.Open(ctx, "invalid", opts)
	if err != nil {
		t.Fatal(err)
	}
	bad := toolStep(t)
	bad.Tools[0].Args = json.RawMessage(`{"unexpected":true}`)
	if _, err = run.Model(ctx, 0, json.RawMessage(`{}`), func(context.Context) (gopi.ModelStep, error) { return bad, nil }); !errors.Is(err, ErrChanged) {
		t.Fatalf("mismatched intent accepted: %v", err)
	}
	var count int
	if err = db.QueryRowContext(ctx, "SELECT count(*) FROM gopi_tools WHERE run_id='invalid'").Scan(&count); err != nil || count != 0 {
		t.Fatalf("invalid intent committed: %d %v", count, err)
	}
	run, err = s.Open(ctx, "tamper", opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = run.Model(ctx, 0, json.RawMessage(`{}`), func(context.Context) (gopi.ModelStep, error) { return toolStep(t), nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = db.ExecContext(ctx, "UPDATE gopi_tools SET intent=? WHERE run_id='tamper'", `{"Name":"save","Args":{"unexpected":true}}`); err != nil {
		t.Fatal(err)
	}
	if _, err = run.Tool(ctx, 0, 0); !errors.Is(err, ErrChanged) || calls != 0 {
		t.Fatalf("corrupted intent dispatched: %d %v", calls, err)
	}
}

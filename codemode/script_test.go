package codemode_test

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"path/filepath"
	"testing"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/codemode"
	"github.com/godeps/gopi/durable"
	"github.com/stretchr/testify/require"
)

type scriptFixture struct{ diverge bool }

func (f scriptFixture) Execute(ctx context.Context, _ string, _ []string, call func(context.Context, string, json.RawMessage) (gopi.ToolResult, error)) (json.RawMessage, error) {
	r, e := call(ctx, "echo", json.RawMessage(`{"text":"first"}`))
	if e != nil {
		return nil, e
	}
	if f.diverge {
		return json.RawMessage(`"wrong early finish"`), nil
	}
	r, e = call(ctx, "echo", json.RawMessage(`{"text":"`+r.Content+`"}`))
	if e != nil {
		return nil, e
	}
	return json.Marshal(r.Content)
}
func TestScriptReplayAndDivergence(t *testing.T) {
	ctx := t.Context()
	s, db, e := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "script.db"))
	require.NoError(t, e)
	defer db.Close()
	spec := codemode.ScriptSpec{Source: "fixture", EngineVersion: "fixture-v1", Allowed: []string{"echo"}, MaxCalls: 4, Timeout: 10000000000}
	calls := 0
	cp, e := s.Open(ctx, "script", durable.Options{Binding: "script-v1", ReconcileModel: codemode.ScriptReconciler(spec), Execute: func(_ context.Context, _ durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
		calls++
		var a struct{ Text string }
		if e := json.Unmarshal(in.Args, &a); e != nil {
			return gopi.ToolResult{}, e
		}
		return gopi.ToolResult{Content: a.Text}, nil
	}})
	require.NoError(t, e)
	for range 2 {
		out, e := codemode.RunScript(ctx, spec, scriptFixture{}, cp)
		require.NoError(t, e)
		require.JSONEq(t, `"first"`, string(out))
	}
	_, e = codemode.RunScript(ctx, spec, scriptFixture{diverge: true}, cp)
	require.Error(t, e)
	require.Equal(t, 2, calls)
}
func TestStreamSandboxProtocol(t *testing.T) {
	sandbox := codemode.StreamSandbox{Connect: func(context.Context) (io.ReadWriteCloser, error) {
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			dec, enc := json.NewDecoder(b), json.NewEncoder(b)
			var request map[string]any
			if dec.Decode(&request) != nil {
				return
			}
			if enc.Encode(map[string]any{"type": "call", "id": 1, "name": "echo", "args": map[string]string{"text": "hi"}}) != nil {
				return
			}
			var receipt map[string]any
			if dec.Decode(&receipt) != nil {
				return
			}
			_ = enc.Encode(map[string]any{"type": "done", "result": receipt["content"]})
		}()
		return a, nil
	}}
	out, e := sandbox.Execute(t.Context(), "fixture", []string{"echo"}, func(_ context.Context, _ string, _ json.RawMessage) (gopi.ToolResult, error) {
		return gopi.ToolResult{Content: "hi"}, nil
	})
	require.NoError(t, e)
	require.JSONEq(t, `"hi"`, string(out))
}

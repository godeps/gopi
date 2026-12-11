package codemode_test

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/codemode"
	"github.com/godeps/gopi/durable"
	"github.com/stretchr/testify/require"
)

type childStream struct {
	in   io.WriteCloser
	out  io.ReadCloser
	cmd  *exec.Cmd
	once sync.Once
}

func (c *childStream) Read(p []byte) (int, error)  { return c.out.Read(p) }
func (c *childStream) Write(p []byte) (int, error) { return c.in.Write(p) }
func (c *childStream) Close() error {
	c.once.Do(func() { _ = c.in.Close(); _ = c.out.Close(); _ = c.cmd.Process.Kill(); _ = c.cmd.Wait() })
	return nil
}
func TestLiveQuickJSReplay(t *testing.T) {
	adapter := os.Getenv("GOPI_QUICKJS_ADAPTER")
	if adapter == "" {
		t.Skip("opt-in pinned QuickJS adapter not supplied")
	}
	node, e := exec.LookPath("node")
	require.NoError(t, e)
	sandbox := codemode.StreamSandbox{Connect: func(ctx context.Context) (io.ReadWriteCloser, error) {
		cmd := exec.CommandContext(ctx, node, adapter)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
		cmd.Stderr = os.Stderr
		in, e := cmd.StdinPipe()
		if e != nil {
			return nil, e
		}
		out, e := cmd.StdoutPipe()
		if e != nil {
			in.Close()
			return nil, e
		}
		if e = cmd.Start(); e != nil {
			in.Close()
			out.Close()
			return nil, e
		}
		return &childStream{in: in, out: out, cmd: cmd}, nil
	}}
	spec := codemode.ScriptSpec{Source: `const a=await tools.echo({text:"hello"});const b=await tools.echo({text:a+" world"});return {answer:b,process:typeof process,fetch:typeof fetch,require:typeof require};`, EngineVersion: "pi-codemode-1.9.1", Allowed: []string{"echo"}, MaxCalls: 4, Timeout: 30 * time.Second}
	ctx := t.Context()
	s, db, e := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "quickjs.db"))
	require.NoError(t, e)
	defer db.Close()
	calls := 0
	cp, e := s.Open(ctx, "script", durable.Options{Binding: "quickjs-fixture", ReconcileModel: codemode.ScriptReconciler(spec), Execute: func(_ context.Context, _ durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
		calls++
		var a struct{ Text string }
		if e := json.Unmarshal(in.Args, &a); e != nil {
			return gopi.ToolResult{}, e
		}
		return gopi.ToolResult{Content: a.Text}, nil
	}})
	require.NoError(t, e)
	for range 2 {
		result, e := codemode.RunScript(ctx, spec, sandbox, cp)
		require.NoError(t, e)
		var out struct{ Value map[string]string }
		require.NoError(t, json.Unmarshal(result, &out))
		require.Equal(t, "hello world", out.Value["answer"])
		for _, name := range []string{"process", "fetch", "require"} {
			require.Equal(t, "undefined", out.Value[name])
		}
	}
	require.Equal(t, 2, calls)
}

package codemode_test

import (
	"context"
	"encoding/json"
	"github.com/godeps/gopi"
	"github.com/godeps/gopi/codemode"
	"github.com/godeps/gopi/durable"
	"github.com/stretchr/testify/require"
	"path/filepath"
	"testing"
)

func TestReplayAndRoster(t *testing.T) {
	s, db, e := durable.OpenSQLite(t.Context(), filepath.Join(t.TempDir(), "code.db"))
	require.NoError(t, e)
	defer db.Close()
	calls := 0
	cp, e := s.Open(t.Context(), "plan", durable.Options{Binding: "explicit", Execute: func(_ context.Context, _ durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
		calls++
		if in.Name == "read" {
			return gopi.ToolResult{Content: `{"id":7}`}, nil
		}
		return gopi.ToolResult{Content: string(in.Args)}, nil
	}})
	require.NoError(t, e)
	p := codemode.Plan{Steps: []codemode.Step{{Tool: "read", Args: json.RawMessage("{}")}, {Tool: "echo", Args: json.RawMessage(`{"id":{"$receipt":0,"$pointer":"/id"}}`)}}}
	_, e = codemode.Run(t.Context(), p, []string{"read"}, cp)
	require.Error(t, e)
	require.Zero(t, calls)
	for i := 0; i < 2; i++ {
		r, e := codemode.Run(t.Context(), p, []string{"read", "echo"}, cp)
		require.NoError(t, e)
		require.JSONEq(t, `{"id":7}`, r.Receipts[1].Content)
	}
	require.Equal(t, 2, calls)
}

package workspace_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/tools/workspace"
	"github.com/stretchr/testify/require"
)

func TestScopedWriteEditAndReconcile(t *testing.T) {
	root := t.TempDir()
	w, e := workspace.New(workspace.Config{Root: root, Writes: true, Authorize: func(context.Context, durable.ToolRef, gopi.ToolIntent) (bool, error) { return true, nil }})
	require.NoError(t, e)
	defer w.Close()
	ctx := t.Context()
	require.Len(t, w.Catalog(), 4)
	ref := durable.ToolRef{OperationID: strings.Repeat("a", 64)}
	write := gopi.ToolIntent{Name: "write_file", Args: json.RawMessage(`{"path":"a.txt","text":"one","expected":"absent"}`)}
	r, e := w.Execute(ctx, ref, write)
	require.NoError(t, e)
	require.False(t, r.Failed)
	var receipt map[string]string
	require.NoError(t, json.Unmarshal([]byte(r.Content), &receipt))
	b, e := os.ReadFile(filepath.Join(root, "a.txt"))
	require.NoError(t, e)
	require.Equal(t, "one", string(b))
	recovered, ok, e := w.Reconcile(ctx, ref, write)
	require.NoError(t, e)
	require.True(t, ok)
	require.Equal(t, r, recovered)
	args, _ := json.Marshal(map[string]string{"path": "a.txt", "old": "one", "new": "two", "expected": receipt["sha256"]})
	edit := gopi.ToolIntent{Name: "edit_file", Args: args}
	r, e = w.Execute(ctx, durable.ToolRef{OperationID: strings.Repeat("b", 64)}, edit)
	require.NoError(t, e)
	require.False(t, r.Failed)
	b, e = os.ReadFile(filepath.Join(root, "a.txt"))
	require.NoError(t, e)
	require.Equal(t, "two", string(b))
	_, ok, e = w.Reconcile(ctx, ref, write)
	require.NoError(t, e)
	require.False(t, ok)
	r, e = w.Execute(ctx, ref, gopi.ToolIntent{Name: "read_file", Args: json.RawMessage(`{"path":"../secret"}`)})
	require.NoError(t, e)
	require.True(t, r.Failed)
	r, e = w.Execute(ctx, ref, gopi.ToolIntent{Name: "read_file", Args: json.RawMessage(`{"path":".gopi-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.receipt"}`)})
	require.NoError(t, e)
	require.True(t, r.Failed)
}

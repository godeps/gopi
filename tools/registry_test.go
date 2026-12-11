package tools_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/tools"
	"github.com/stretchr/testify/require"
)

func TestRegistryChecksAuthorizationAndValidation(t *testing.T) {
	calls := 0
	allowed := false
	schema := json.RawMessage(`{"type":"object","required":["value"]}`)
	registry, err := tools.New([]tools.Registration{{Definition: gopi.Tool{Name: "write", InputSchema: schema}, Validate: func(raw json.RawMessage) error {
		var obj map[string]string
		if json.Unmarshal(raw, &obj) != nil || obj["value"] == "" {
			return errors.New("missing value")
		}
		return nil
	}, Invoke: func(_ context.Context, ref durable.ToolRef, _ gopi.ToolIntent) (gopi.ToolResult, error) {
		require.Equal(t, "stable-op", ref.OperationID)
		calls++
		return gopi.ToolResult{Content: "receipt"}, nil
	}}}, func(context.Context, durable.ToolRef, gopi.ToolIntent) (bool, error) { return allowed, nil })
	require.NoError(t, err)
	schema[0] = 'x'
	listing := registry.Catalog()
	listing[0].InputSchema[0] = 'x'
	require.True(t, json.Valid(registry.Catalog()[0].InputSchema))
	ref := durable.ToolRef{OperationID: "stable-op"}
	in := gopi.ToolIntent{Name: "write", Args: json.RawMessage(`{"value":"x"}`)}
	r, err := registry.Execute(t.Context(), ref, in)
	require.NoError(t, err)
	require.True(t, r.Failed)
	allowed = true
	for _, bad := range []gopi.ToolIntent{{Name: "write", Args: json.RawMessage(`{}`)}, {Name: "unknown", Args: json.RawMessage(`{"value":"x"}`)}} {
		r, err = registry.Execute(t.Context(), ref, bad)
		require.NoError(t, err)
		require.True(t, r.Failed)
	}
	require.Zero(t, calls)
	r, err = registry.Execute(t.Context(), ref, in)
	require.NoError(t, err)
	require.Equal(t, "receipt", r.Content)
	require.Equal(t, 1, calls)
}

package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/godeps/gopi/mcp"
	"github.com/stretchr/testify/require"
)

func TestExplicitMCPAuthorizationAndResponseIdentity(t *testing.T) {
	var calls atomic.Int32
	var wrong atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     any
			Method string
		}
		require.NoError(t, json.NewDecoder(r.Body).Decode(&req))
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}}
		case "notifications/initialized":
			w.WriteHeader(202)
			return
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}}
		case "tools/call":
			calls.Add(1)
			result = map[string]any{"content": []map[string]string{{"type": "text", "text": "ok"}}, "isError": false}
			if wrong.Load() {
				req.ID = 9999
			}
		}
		require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}))
	}))
	defer srv.Close()
	c, err := mcp.NewHTTP(mcp.Config{Name: "fixture", URL: srv.URL, HTTPClient: srv.Client(), Authorize: func(_ context.Context, name string, _ json.RawMessage) (bool, error) { return name == "echo", nil }})
	require.NoError(t, err)
	defer c.Close()
	list, err := c.ListTools(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 1)
	list[0].InputSchema[0] = 'x'
	again, err := c.ListTools(t.Context())
	require.NoError(t, err)
	require.True(t, json.Valid(again[0].InputSchema))
	_, err = c.Call(t.Context(), "denied", json.RawMessage("{}"))
	require.Error(t, err)
	require.Zero(t, calls.Load())
	result, err := c.Call(t.Context(), "echo", json.RawMessage("{}"))
	require.NoError(t, err)
	require.Contains(t, string(result), "ok")
	wrong.Store(true)
	_, err = c.Call(t.Context(), "echo", json.RawMessage("{}"))
	require.Error(t, err)
	require.EqualValues(t, 2, calls.Load())
}

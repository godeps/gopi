package mcp_test

import (
	"bufio"
	"context"
	"encoding/json"
	"github.com/godeps/gopi/mcp"
	"github.com/stretchr/testify/require"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"
)

func TestExplicitStdioConnector(t *testing.T) {
	var connections, calls atomic.Int32
	c, err := mcp.NewStdio(mcp.StdioConfig{Name: "fixture", Timeout: time.Second, Authorize: func(_ context.Context, name string, _ json.RawMessage) (bool, error) { return name == "echo", nil }, Connect: func(context.Context) (io.ReadWriteCloser, error) {
		connections.Add(1)
		a, b := net.Pipe()
		go func() {
			defer b.Close()
			scan := bufio.NewScanner(b)
			enc := json.NewEncoder(b)
			for scan.Scan() {
				var req struct {
					ID     any
					Method string
				}
				if json.Unmarshal(scan.Bytes(), &req) != nil {
					return
				}
				if req.ID == nil {
					continue
				}
				var result any
				switch req.Method {
				case "initialize":
					result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{}}
				case "tools/list":
					result = map[string]any{"tools": []any{map[string]any{"name": "echo", "inputSchema": map[string]any{"type": "object"}}}}
				case "tools/call":
					calls.Add(1)
					result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "ok"}}}
				}
				if enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}) != nil {
					return
				}
			}
		}()
		return a, nil
	}})
	require.NoError(t, err)
	defer c.Close()
	_, err = c.Call(t.Context(), "denied", json.RawMessage("{}"))
	require.Error(t, err)
	require.Zero(t, connections.Load())
	list, err := c.ListTools(t.Context())
	require.NoError(t, err)
	require.Len(t, list, 1)
	raw, err := c.Call(t.Context(), "echo", json.RawMessage("{}"))
	require.NoError(t, err)
	require.Contains(t, string(raw), "ok")
	require.EqualValues(t, 1, calls.Load())
	require.EqualValues(t, 1, connections.Load())
}

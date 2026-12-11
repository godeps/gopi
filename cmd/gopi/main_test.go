package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/godeps/gopi/durable"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func TestStandaloneCLIReplayAndRPC(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
	}))
	defer server.Close()
	db := filepath.Join(t.TempDir(), "cli.db")
	opts := []string{"--db", db, "--id", "task", "--prompt", "hello", "--endpoint", server.URL, "--model", "fixture", "--account", "local"}
	for range 2 {
		var out bytes.Buffer
		require.NoError(t, runCLI(t.Context(), append([]string{"run"}, opts...), bytes.NewReader(nil), &out, func(string) string { return "" }))
		var got durable.Task
		require.NoError(t, json.Unmarshal(out.Bytes(), &got))
		require.Equal(t, durable.Succeeded, got.State)
	}
	require.EqualValues(t, 1, calls.Load())
	var out bytes.Buffer
	require.NoError(t, runCLI(t.Context(), []string{"rpc", "--db", db}, bytes.NewBufferString("{\"method\":\"status\",\"id\":\"task\"}\n"), &out, func(string) string { return "" }))
	require.Contains(t, out.String(), "succeeded")
}

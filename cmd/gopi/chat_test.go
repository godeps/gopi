package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestChatPersistsConversationAcrossInvocations(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Role, Content string }
		}
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			http.Error(w, "bad", 400)
			return
		}
		n := calls.Add(1)
		if n == 2 && len(body.Messages) != 3 {
			t.Errorf("expected prior user and assistant plus new user, got %d", len(body.Messages))
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"reply-%d"},"finish_reason":"stop"}]}`, n)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "chat.db")
	flags := []string{"chat", "--db", path, "--id", "chat", "--endpoint", srv.URL, "--model", "fixture", "--account", "local"}
	for _, input := range []string{"first\n/quit\n", "second\n/history\n/quit\n"} {
		var out bytes.Buffer
		require.NoError(t, runCLI(t.Context(), flags, bytes.NewBufferString(input), &out, func(string) string { return "" }))
		require.Contains(t, out.String(), "reply-")
	}
	require.EqualValues(t, 2, calls.Load())
	var out bytes.Buffer
	require.NoError(t, runCLI(t.Context(), []string{"history", "--db", path, "--id", "chat"}, bytes.NewReader(nil), &out, func(string) string { return "" }))
	require.Contains(t, out.String(), "reply-1")
	require.Contains(t, out.String(), "reply-2")
}

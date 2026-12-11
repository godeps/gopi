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

	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/session"
	"github.com/stretchr/testify/require"
)

func TestImportCLIContinuesWithoutHistoricalDispatch(t *testing.T) {
	root := t.TempDir()
	legacy, e := session.New(session.Options{Directory: root})
	require.NoError(t, e)
	_, e = legacy.Append(ai.Message{Role: ai.RoleUser, Content: "old question"})
	require.NoError(t, e)
	_, e = legacy.Append(ai.Message{Role: ai.RoleAssistant, Content: "old answer"})
	require.NoError(t, e)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var in struct {
			Messages []struct{ Role, Content string }
		}
		if json.NewDecoder(r.Body).Decode(&in) != nil {
			http.Error(w, "bad", 400)
			return
		}
		if len(in.Messages) != 3 || in.Messages[0].Content != "old question" || in.Messages[1].Content != "old answer" {
			t.Error("lost imported context")
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"continued"},"finish_reason":"stop"}]}`)
	}))
	defer srv.Close()
	cfg := []string{"--db", filepath.Join(root, "new.db"), "--id", "migrated", "--endpoint", srv.URL, "--model", "fixture", "--account", "local"}
	run := func(method string, extra ...string) string {
		args := append([]string{method}, cfg...)
		args = append(args, extra...)
		var out bytes.Buffer
		require.NoError(t, runCLI(t.Context(), args, bytes.NewReader(nil), &out, func(string) string { return "" }))
		return out.String()
	}
	run("import-session", "--session-file", legacy.File())
	require.Zero(t, calls.Load())
	require.Contains(t, run("send", "--input-id", "new", "--prompt", "continue"), "continued")
	require.EqualValues(t, 1, calls.Load())
	run("import-session", "--session-file", legacy.File())
	require.EqualValues(t, 1, calls.Load())
	require.Contains(t, run("history"), "continued")
}

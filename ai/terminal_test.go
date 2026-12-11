package ai_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/godeps/gopi/ai"
	"github.com/stretchr/testify/require"
)

func TestDurableProvidersRejectIncompleteToolStreams(t *testing.T) {
	cases := []struct {
		name                         string
		protocol                     ai.RouterType
		prefix, completed, truncated string
	}{
		{"chat", ai.OpenAI,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call-1","type":"function","function":{"name":"write","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`,
			`{"choices":[{"delta":{},"finish_reason":"length"}]}`},
		{"anthropic", ai.Anthropic,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call-1","name":"write","input":{}}}
{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use"}}
{"type":"message_stop"}`,
			`{"type":"message_delta","delta":{"stop_reason":"max_tokens"}}
{"type":"message_stop"}`},
		{"gemini", ai.Gemini,
			`{"candidates":[{"content":{"parts":[{"functionCall":{"name":"write","args":{}}}]}}]}`,
			`{"candidates":[{"finishReason":"STOP"}]}`,
			`{"candidates":[{"finishReason":"MAX_TOKENS"}]}`},
		{"responses", ai.OpenAIResponses,
			`{"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call-1","name":"write","arguments":"{}"}}
{"type":"response.output_item.done","output_index":0,"item":{"type":"function_call","id":"fc_1","call_id":"call-1","name":"write","arguments":"{}"}}`,
			`{"type":"response.completed","response":{}}`,
			`{"type":"response.incomplete","response":{"incomplete_details":{"reason":"max_output_tokens"}}}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, mode := range []string{"missing", "truncated", "complete"} {
				t.Run(mode, func(t *testing.T) {
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						w.Header().Set("Content-Type", "text/event-stream")
						write := func(lines string) {
							for _, line := range splitLines(lines) {
								fmt.Fprintf(w, "data: %s\n\n", line)
							}
						}
						write(c.prefix)
						switch mode {
						case "truncated":
							write(c.truncated)
						case "complete":
							write(c.completed)
						}
					}))
					defer server.Close()
					client, e := ai.New(ai.Config{Model: ai.ModelConfig{Name: "fixture", BaseURL: server.URL, API: c.protocol}})
					require.NoError(t, e)
					msg, e := client.Complete(context.Background(), ai.Request{}, true, nil)
					if mode != "complete" {
						require.Error(t, e)
						return
					}
					require.NoError(t, e)
					require.Len(t, msg.ToolCalls, 1)
					require.Equal(t, "write", msg.ToolCalls[0].Function.Name)
				})
			}
		})
	}
}
func splitLines(s string) []string {
	var out []string
	for _, line := range strings.Split(s, "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func TestChatTruncatedLastChunkCannotIntroduceTool(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call","type":"function","function":{"name":"write","arguments":"{}"}}]},"finish_reason":"length"}]}`)
		fmt.Fprintln(w)
	}))
	defer server.Close()
	c, e := ai.New(ai.Config{Model: ai.ModelConfig{Name: "fixture", BaseURL: server.URL}})
	require.NoError(t, e)
	_, e = c.Complete(t.Context(), ai.Request{}, true, nil)
	require.Error(t, e)
}

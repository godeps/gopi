package ai_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/godeps/gopi/ai"
	"github.com/stretchr/testify/require"
)

func TestIndependentClientAndCatalog(t *testing.T) {
	var calls, resolutions atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		require.Equal(t, "Bearer resolved", r.Header.Get("Authorization"))
		var body map[string]any
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		require.Equal(t, "fixture", body["model"])
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":2,"total_tokens":22}}`)
	}))
	defer server.Close()
	catalog := ai.NewCatalog()
	require.NoError(t, catalog.RegisterProvider(ai.ProviderConfig{ID: "p", Protocol: ai.OpenAI, BaseURL: server.URL, HTTPClient: server.Client(), Credential: func(ctx context.Context, id string) (string, error) {
		resolutions.Add(1)
		require.Equal(t, "m", id)
		return "resolved", nil
	}}))
	require.NoError(t, catalog.RegisterModel(ai.Model{ID: "m", ProviderID: "p", Name: "fixture", MaxTokens: 64}))
	require.Len(t, catalog.Models(), 1)
	require.Zero(t, resolutions.Load())
	c, err := catalog.Client(t.Context(), "m")
	require.NoError(t, err)
	result, err := c.Complete(t.Context(), ai.Request{History: []ai.Message{{Role: ai.RoleUser, Content: "hello"}}}, false, nil)
	require.NoError(t, err)
	require.Equal(t, "ok", result.Content)
	require.EqualValues(t, 20, result.Usage.PromptTokens)
	require.EqualValues(t, 1, calls.Load())
	require.EqualValues(t, 1, resolutions.Load())
}
func TestIndependentStreamRejectsPartialAndRedirect(t *testing.T) {
	for _, redirect := range []bool{false, true} {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if redirect {
				w.Header().Set("Location", "/other")
				w.WriteHeader(307)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"partial\"}}]}\n\n")
		}))
		c, err := ai.New(ai.Config{Model: ai.ModelConfig{Name: "fixture", BaseURL: srv.URL}, HTTPClient: srv.Client()})
		require.NoError(t, err)
		_, err = c.Complete(t.Context(), ai.Request{}, true, nil)
		require.Error(t, err)
		require.EqualValues(t, 1, calls.Load())
		srv.Close()
	}
}

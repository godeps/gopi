package agent_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/agent"
	"github.com/stretchr/testify/require"
)

type blocking struct{ entered chan struct{} }

func (b blocking) Model(ctx context.Context, _ int, _ json.RawMessage, _ func(context.Context) (gopi.ModelStep, error)) (gopi.ModelStep, error) {
	close(b.entered)
	<-ctx.Done()
	return gopi.ModelStep{}, ctx.Err()
}
func (b blocking) Tool(context.Context, int, int) (gopi.ToolResult, error) { panic("unexpected tool") }
func TestLifecycle(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("unexpected provider call") }))
	defer server.Close()
	a, err := agent.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: server.URL}})
	require.NoError(t, err)
	cp := blocking{entered: make(chan struct{})}
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go func() { _, err := a.Prompt(ctx, gopi.Request{}, cp); done <- err }()
	select {
	case <-cp.entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	require.True(t, a.State().Running)
	_, err = a.Prompt(ctx, gopi.Request{}, cp)
	require.ErrorIs(t, err, agent.ErrBusy)
	require.ErrorIs(t, a.Steer(ctx, "1", "guide"), agent.ErrSteeringUnsupported)
	require.True(t, a.Abort())
	require.NoError(t, a.WaitForIdle(ctx))
	require.ErrorIs(t, <-done, context.Canceled)
	require.False(t, a.State().Running)
}

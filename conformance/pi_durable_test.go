package conformance_test

import (
	"context"
	"encoding/json"
	"iter"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/conversation"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
)

type fifoSource struct {
	calls            atomic.Int32
	entered, release chan struct{}
}

func (s *fifoSource) Stream(ctx context.Context, _ ai.Request) iter.Seq2[ai.StreamEvent, error] {
	return func(yield func(ai.StreamEvent, error) bool) {
		n := s.calls.Add(1)
		if n == 1 {
			close(s.entered)
			select {
			case <-s.release:
			case <-ctx.Done():
				yield(ai.StreamEvent{}, ctx.Err())
				return
			}
		}
		m := gopi.Message{Role: gopi.RoleAssistant, Content: []string{"first", "second", "third"}[n-1]}
		yield(ai.StreamEvent{Type: ai.Done, Final: &m}, nil)
	}
}

type durableTrace struct {
	Queued     bool     `json:"queued"`
	Stable     bool     `json:"stable"`
	ModelCalls int32    `json:"modelCalls"`
	Messages   []string `json:"messages"`
}

func TestPinnedPiDurableFIFOAndReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "pi.db")
	s, db, e := durable.OpenSQLite(ctx, path)
	require.NoError(t, e)
	defer func() { db.Close() }()
	c, e := conversation.New(ctx, s, durable.ConversationSpec{ID: "root", Binding: "fixture", Version: "v1"})
	require.NoError(t, e)
	source := &fifoSource{entered: make(chan struct{}), release: make(chan struct{})}
	factory := func(context.Context, durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Source: source})
		return r, durable.Options{Binding: "fixture"}, e
	}
	newWorker := func(s *durable.Store) *task.Worker {
		w, e := task.New(task.Config{Store: s, WorkerID: "worker", Version: "v1", LeaseTTL: 10 * time.Second, Factory: factory})
		require.NoError(t, e)
		return w
	}
	msg := func(s string) gopi.Message { return gopi.Message{Role: gopi.RoleUser, Content: s} }
	a, e := c.Prompt(ctx, "a", msg("a"))
	require.NoError(t, e)
	w := newWorker(s)
	done := make(chan error, 1)
	go func() { _, e := w.RunTask(ctx, a.TaskID); done <- e }()
	select {
	case <-source.entered:
	case <-time.After(5 * time.Second):
		t.Fatal("model did not begin")
	}
	b, e := c.FollowUp(ctx, "b", msg("b"))
	require.NoError(t, e)
	tr := durableTrace{Queued: b.State == durable.ConversationPending}
	close(source.release)
	require.NoError(t, <-done)
	_, e = w.RunTask(ctx, b.TaskID)
	require.NoError(t, e)
	stable := c.ID()
	require.NoError(t, db.Close())
	s, db, e = durable.OpenSQLite(ctx, path)
	require.NoError(t, e)
	c, e = conversation.Open(ctx, s, stable)
	require.NoError(t, e)
	tr.Stable = c.ID() == stable
	third, e := c.Prompt(ctx, "c", msg("c"))
	require.NoError(t, e)
	_, e = newWorker(s).RunTask(ctx, third.TaskID)
	require.NoError(t, e)
	history, e := c.History(ctx)
	require.NoError(t, e)
	for _, m := range history {
		tr.Messages = append(tr.Messages, string(m.Role)+":"+m.Content)
	}
	tr.ModelCalls = source.calls.Load()
	require.Equal(t, durableTrace{Queued: true, Stable: true, ModelCalls: 3, Messages: []string{"user:a", "assistant:first", "user:b", "assistant:second", "user:c", "assistant:third"}}, tr)
	if path := os.Getenv("GOPI_PI_DURABLE_TRACE"); path != "" {
		raw, e := os.ReadFile(path)
		require.NoError(t, e)
		var upstream durableTrace
		require.NoError(t, json.Unmarshal(raw, &upstream))
		require.Equal(t, upstream, tr)
	}
}

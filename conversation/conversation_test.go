package conversation_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/conversation"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
)

func TestDurableFIFOAcrossReopen(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "conversation.db")
	s, db, err := durable.OpenSQLite(ctx, path)
	require.NoError(t, err)
	c, err := conversation.New(ctx, s, durable.ConversationSpec{ID: "thread", Version: "v1", Binding: "fixture"})
	require.NoError(t, err)
	msg := func(text string) gopi.Message { return gopi.Message{Role: gopi.RoleUser, Content: text} }
	first, err := c.Prompt(ctx, "1", msg("first"))
	require.NoError(t, err)
	require.Equal(t, "queued", first.State)
	second, err := c.FollowUp(ctx, "2", msg("second"))
	require.NoError(t, err)
	require.Equal(t, "pending", second.State)
	third, err := c.FollowUp(ctx, "3", msg("cancel me"))
	require.NoError(t, err)
	require.Equal(t, "pending", third.State)
	require.NoError(t, c.CancelPending(ctx, "3"))
	same, err := c.FollowUp(ctx, "2", msg("second"))
	require.NoError(t, err)
	require.Equal(t, second.TaskID, same.TaskID)
	require.Equal(t, second.Sequence, same.Sequence)
	_, err = c.FollowUp(ctx, "2", msg("changed"))
	require.ErrorIs(t, err, durable.ErrChanged)
	_, err = s.GetTask(ctx, second.TaskID)
	require.Error(t, err)
	require.NoError(t, db.Close())
	s, db, err = durable.OpenSQLite(ctx, path)
	require.NoError(t, err)
	defer db.Close()
	c, err = conversation.Open(ctx, s, "thread")
	require.NoError(t, err)
	seen := make(chan []string, 2)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []struct{ Role, Content string }
		}
		if e := json.NewDecoder(r.Body).Decode(&in); e != nil {
			http.Error(w, "invalid", 400)
			return
		}
		var text []string
		for _, m := range in.Messages {
			if m.Role != "system" {
				text = append(text, m.Content)
			}
		}
		seen <- text
		n := calls.Add(1)
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"answer-%d"},"finish_reason":"stop"}]}`, n)
	}))
	defer srv.Close()
	w, err := task.New(task.Config{Store: s, WorkerID: "w", Version: "v1", LeaseTTL: 2 * time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: srv.URL}})
		return r, durable.Options{Binding: t.Binding}, e
	}})
	require.NoError(t, err)
	a, err := w.RunOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, first.TaskID, a.TaskID)
	st, err := c.State(ctx)
	require.NoError(t, err)
	require.Equal(t, second.TaskID, st.ActiveTask)
	require.Equal(t, []string{"first"}, <-seen)
	a, err = w.RunOnce(ctx)
	require.NoError(t, err)
	require.Equal(t, second.TaskID, a.TaskID)
	require.Equal(t, []string{"first", "answer-1", "second"}, <-seen)
	st, err = c.State(ctx)
	require.NoError(t, err)
	require.Empty(t, st.ActiveTask)
	require.Len(t, st.Context.History, 4)
	require.Equal(t, "answer-2", st.Context.History[3].Content)
	ts, err := c.Turns(ctx, 0, 10)
	require.NoError(t, err)
	require.Len(t, ts, 3)
	require.Equal(t, "succeeded", ts[0].State)
	require.Equal(t, "succeeded", ts[1].State)
	require.Equal(t, "cancelled", ts[2].State)
	_, err = w.RunOnce(ctx)
	require.ErrorIs(t, err, durable.ErrNoTask)
	require.EqualValues(t, 2, calls.Load())
}

func TestBlockedConversationDoesNotAdvanceAndReplayIsAtomic(t *testing.T) {
	ctx := t.Context()
	s, db, err := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "blocked.db"))
	require.NoError(t, err)
	defer db.Close()
	c, err := conversation.New(ctx, s, durable.ConversationSpec{ID: "c", Version: "v1", Binding: "b"})
	require.NoError(t, err)
	first, err := c.Prompt(ctx, "1", gopi.Message{Role: gopi.RoleUser, Content: "first"})
	require.NoError(t, err)
	second, err := c.FollowUp(ctx, "2", gopi.Message{Role: gopi.RoleUser, Content: "second"})
	require.NoError(t, err)
	_, l, err := s.ClaimTask(ctx, "a", "v1", time.Second)
	require.NoError(t, err)
	require.NoError(t, s.FinishTask(ctx, l, durable.Blocked, json.RawMessage(`{"reason":"unknown"}`)))
	_, _, err = s.ClaimTask(ctx, "b", "v1", time.Second)
	require.ErrorIs(t, err, durable.ErrNoTask)
	st, err := c.State(ctx)
	require.NoError(t, err)
	require.Equal(t, first.TaskID, st.ActiveTask)
	require.Empty(t, st.Context.History)
	require.NoError(t, s.ResumeTask(ctx, first.TaskID))
	_, l, err = s.ClaimTask(ctx, "b", "v1", time.Second)
	require.NoError(t, err)
	// A fabricated successful result cannot commit without a model checkpoint.
	fake, _ := json.Marshal(gopi.Result{Final: &gopi.Message{Role: gopi.RoleAssistant, Content: "fake"}})
	require.ErrorIs(t, s.FinishTask(ctx, l, durable.Succeeded, fake), durable.ErrChanged)
	st, err = c.State(ctx)
	require.NoError(t, err)
	require.Equal(t, first.TaskID, st.ActiveTask)
	require.NoError(t, s.FinishTask(ctx, l, durable.Failed, json.RawMessage(`{"reason":"failed"}`)))
	st, err = c.State(ctx)
	require.NoError(t, err)
	require.True(t, st.Paused)
	require.Empty(t, st.ActiveTask)
	_, _, err = s.ClaimTask(ctx, "b", "v1", time.Second)
	require.ErrorIs(t, err, durable.ErrNoTask)
	require.NoError(t, c.Resume(ctx))
	st, err = c.State(ctx)
	require.NoError(t, err)
	require.Equal(t, second.TaskID, st.ActiveTask)
}

// The child exits after a real SQLite checkpoint has committed, before
// FinishTask. The parent reopens the database and executes the actual worker.
func TestProcessRestartAfterFinalCheckpoint(t *testing.T) {
	path := os.Getenv("GOPI_TEST_CRASH_DB")
	if path != "" {
		s, _, err := durable.OpenSQLite(t.Context(), path)
		if err != nil {
			os.Exit(91)
		}
		task0, lease, err := s.ClaimTask(t.Context(), "crash-owner", "crash-v1", 150*time.Millisecond)
		if err != nil {
			os.Exit(92)
		}
		cp, err := s.OpenTaskRun(t.Context(), lease, durable.Options{Binding: task0.Binding})
		if err != nil {
			os.Exit(93)
		}
		raw, _ := json.Marshal(gopi.Message{Role: gopi.RoleAssistant, Content: "checkpointed answer"})
		_, err = cp.Model(t.Context(), 0, task0.Request, func(context.Context) (gopi.ModelStep, error) { return gopi.ModelStep{Response: raw}, nil })
		if err != nil {
			os.Exit(94)
		}
		os.Exit(17)
	}
	ctx := t.Context()
	path = filepath.Join(t.TempDir(), "crash.db")
	s, db, err := durable.OpenSQLite(ctx, path)
	require.NoError(t, err)
	c, err := conversation.New(ctx, s, durable.ConversationSpec{ID: "crash", Version: "crash-v1", Binding: "b"})
	require.NoError(t, err)
	first, err := c.Prompt(ctx, "1", gopi.Message{Role: gopi.RoleUser, Content: "first"})
	require.NoError(t, err)
	_, err = c.FollowUp(ctx, "2", gopi.Message{Role: gopi.RoleUser, Content: "next"})
	require.NoError(t, err)
	require.NoError(t, db.Close())
	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := exec.CommandContext(ctx, exe, "-test.run=^TestProcessRestartAfterFinalCheckpoint$")
	cmd.Env = append(os.Environ(), "GOPI_TEST_CRASH_DB="+path)
	err = cmd.Run()
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	require.Equal(t, 17, exit.ExitCode())
	s, db, err = durable.OpenSQLite(ctx, path)
	require.NoError(t, err)
	defer db.Close()
	c, err = conversation.Open(ctx, s, "crash")
	require.NoError(t, err)
	st, err := c.State(ctx)
	require.NoError(t, err)
	require.Empty(t, st.Context.History)
	require.Equal(t, first.TaskID, st.ActiveTask)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.Error(w, "unexpected model request", 500)
	}))
	defer srv.Close()
	w, err := task.New(task.Config{Store: s, WorkerID: "replacement", Version: "crash-v1", LeaseTTL: time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: srv.URL}})
		return r, durable.Options{Binding: t.Binding}, e
	}})
	require.NoError(t, err)
	var out task.Outcome
	require.Eventually(t, func() bool { out, err = w.RunOnce(ctx); return err == nil }, 3*time.Second, 20*time.Millisecond)
	require.Equal(t, first.TaskID, out.TaskID)
	require.Equal(t, "checkpointed answer", out.Result.Final.Content)
	require.Zero(t, calls.Load())
	st, err = c.State(ctx)
	require.NoError(t, err)
	require.Len(t, st.Context.History, 2)
	require.Equal(t, "checkpointed answer", st.Context.History[1].Content)
	require.NotEmpty(t, st.ActiveTask)
}

// Opt-in long-run contract uses real SQLite and loopback deterministic
// provider responses, not a model quality benchmark.
func TestLongConversation(t *testing.T) {
	value := os.Getenv("GOPI_LONG_CONVERSATION_TURNS")
	if value == "" {
		t.Skip("set GOPI_LONG_CONVERSATION_TURNS for a synthetic long-run test")
	}
	n, err := strconv.Atoi(value)
	require.NoError(t, err)
	require.Contains(t, []int{100, 500, 1000}, n)
	ctx := t.Context()
	s, db, err := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "long.db"))
	require.NoError(t, err)
	defer db.Close()
	c, err := conversation.New(ctx, s, durable.ConversationSpec{ID: "long", Binding: "b", Version: "long-v1"})
	require.NoError(t, err)
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Messages []struct{ Role, Content string }
		}
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			http.Error(w, "bad request", 400)
			return
		}
		ordinal := int(calls.Add(1))
		if len(in.Messages) != 2*ordinal-1 || in.Messages[len(in.Messages)-1].Content != fmt.Sprintf("turn-%d", ordinal) {
			t.Errorf("invalid transcript at %d: %d messages", ordinal, len(in.Messages))
		}
		if ordinal > 1 && in.Messages[1].Content != "answer-1" {
			t.Error("lost first response")
		}
		fmt.Fprintf(w, `{"choices":[{"message":{"role":"assistant","content":"answer-%d"},"finish_reason":"stop"}]}`, ordinal)
	}))
	defer srv.Close()
	runner, err := gopi.New(gopi.Config{Model: gopi.ModelConfig{Name: "fixture", BaseURL: srv.URL}})
	require.NoError(t, err)
	w, err := task.New(task.Config{Store: s, WorkerID: "long", Version: "long-v1", LeaseTTL: 10 * time.Second, Factory: func(_ context.Context, t durable.Task) (*gopi.Runner, durable.Options, error) {
		return runner, durable.Options{Binding: t.Binding}, nil
	}})
	require.NoError(t, err)
	start := time.Now()
	for i := 1; i <= n; i++ {
		id := strconv.Itoa(i)
		turn, err := c.FollowUp(ctx, id, gopi.Message{Role: gopi.RoleUser, Content: "turn-" + id})
		require.NoError(t, err)
		out, err := w.RunOnce(ctx)
		require.NoError(t, err)
		require.Equal(t, turn.TaskID, out.TaskID)
		require.Equal(t, "answer-"+id, out.Result.Final.Content)
		if i%100 == 0 {
			t.Logf("%d/%d turns completed in %s", i, n, time.Since(start))
		}
	}
	st, err := c.State(ctx)
	require.NoError(t, err)
	require.Len(t, st.Context.History, 2*n)
	require.Empty(t, st.ActiveTask)
	require.EqualValues(t, n, calls.Load())
	require.True(t, strings.HasSuffix(st.Context.History[len(st.Context.History)-1].Content, strconv.Itoa(n)))
}

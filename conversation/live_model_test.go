package conversation_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

// Opt-in live-provider quality check. No production data, conversation or
// tools are used. Only synthetic facts and a small fixed call budget.
func TestLiveProviderCompactionRecall(t *testing.T) {
	endpoint, name := os.Getenv("GOPI_LIVE_MODEL_URL"), os.Getenv("GOPI_LIVE_MODEL")
	if endpoint == "" || name == "" {
		t.Skip("explicit live provider configuration required")
	}
	key := ""
	if file := os.Getenv("GOPI_LIVE_MODEL_KEY_FILE"); file != "" {
		raw, e := os.ReadFile(file)
		require.NoError(t, e)
		key = strings.TrimSpace(string(raw))
		require.NotEmpty(t, key)
	} else if os.Getenv("GOPI_LIVE_MODEL_KEYLESS") != "1" {
		t.Fatal("explicit credential file or keyless opt-in required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Minute)
	defer cancel()
	cfg := ai.ModelConfig{Name: name, BaseURL: endpoint, APIKey: key, API: ai.OpenAI, MaxTokens: 512}
	client, e := ai.New(ai.Config{Model: cfg})
	require.NoError(t, e)
	path := filepath.Join(t.TempDir(), "live.db")
	s, db, e := durable.OpenSQLite(ctx, path)
	require.NoError(t, e)
	defer func() { db.Close() }()
	conv, e := conversation.New(ctx, s, durable.ConversationSpec{ID: "live-quality", Binding: "live-fixture-v1", Version: "v1", Initial: gopi.Request{System: "You are a test assistant. Preserve fictional project facts accurately. Follow the requested output format. Do not call tools."}})
	require.NoError(t, e)
	var requests atomic.Int32
	factory := func(context.Context, durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Model: cfg, MaxSteps: 1, Timeout: 60 * time.Second, OnEvent: func(v gopi.Event) {
			if v.Kind == gopi.ModelObserved && v.Attempted {
				requests.Add(1)
			}
		}})
		return r, durable.Options{Binding: "live-fixture-v1"}, e
	}
	ask := func(id, prompt string) string {
		turn, e := conv.Prompt(ctx, id, gopi.Message{Role: gopi.RoleUser, Content: prompt})
		require.NoError(t, e)
		w, e := task.New(task.Config{Store: s, WorkerID: "live-test", Version: "v1", LeaseTTL: 15 * time.Second, Factory: factory})
		require.NoError(t, e)
		out, e := w.RunTask(ctx, turn.TaskID)
		// Do not expose provider response bodies or authentication details.
		if e != nil {
			t.Fatalf("live model turn %s failed: task state %s", id, out.State)
		}
		require.Equal(t, durable.Succeeded, out.State)
		require.NotNil(t, out.Result.Final)
		return out.Result.Final.Content
	}
	start := time.Now()
	ask("1", "Fictional project Aurora has an inventory code R7-KITE-491 and a storage color indigo. Remember both facts. Reply ACK.")
	ask("2", "A different fictional project Boreal has a storage color amber. Do not change Aurora. Reply ACK.")
	ask("3", "Write a one-line neutral description of a notebook.")
	ask("4", "What is Boreal's color? Answer only with the color.")
	state, e := conv.State(ctx)
	require.NoError(t, e)
	require.Len(t, state.Context.History, 8)
	// Retain the final complete turn; summarize the first three pairs.
	spec := durable.CompactionSpec{ID: "summary", Expected: durable.ContextDigest(state), SummaryBinding: "same-provider-summary-v1", Cut: 6, MaxOutputTokens: 512}
	change, e := conv.CompactDurable(ctx, spec, client, nil)
	if e != nil {
		t.Fatal("live provider compaction failed")
	}
	// An idempotent repeat must use the existing summary and revision.
	again, e := conv.CompactDurable(ctx, spec, client, nil)
	require.NoError(t, e)
	require.Equal(t, change, again)
	state, e = conv.State(ctx)
	require.NoError(t, e)
	require.Len(t, state.Context.History, 3)
	if !strings.Contains(state.Context.History[0].Content, "R7-KITE-491") || !strings.Contains(strings.ToLower(state.Context.History[0].Content), "indigo") {
		t.Fatal("summary lost synthetic facts")
	}
	require.NoError(t, db.Close())
	s, db, e = durable.OpenSQLite(ctx, path)
	require.NoError(t, e)
	conv, e = conversation.Open(ctx, s, "live-quality")
	require.NoError(t, e)
	answer := ask("5", "Recall the original fictional Aurora inventory code and color. Return exactly a JSON object with string keys code and color.")
	answer = strings.TrimSpace(answer)
	if strings.HasPrefix(answer, "```") {
		answer = strings.TrimSpace(strings.TrimPrefix(answer, "```json"))
		answer = strings.TrimSpace(strings.TrimSuffix(answer, "```"))
	}
	var parsed map[string]string
	if json.Unmarshal([]byte(answer), &parsed) != nil {
		t.Fatal("live recall did not return requested JSON")
	}
	require.Equal(t, "R7-KITE-491", parsed["code"])
	require.Equal(t, "indigo", strings.ToLower(parsed["color"]))
	history, e := conv.History(ctx)
	require.NoError(t, e)
	require.Len(t, history, 10)
	require.EqualValues(t, 5, requests.Load())
	t.Logf("live synthetic recall: 2/2 facts; 5 committed chat model requests; 1 summary attempt; original history %d; duration %s", len(history), time.Since(start))
}

package conversation_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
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

// Explicit opt-in. Thirty synthetic live turns and two summary calls are
// the entire call budget; no tools, retries, or actual user history.
func TestLiveProviderThirtyTurnRecall(t *testing.T) {
	if os.Getenv("GOPI_LIVE_LONG") != "1" {
		t.Skip("explicit 32-call live test opt-in required")
	}
	endpoint, name := os.Getenv("GOPI_LIVE_MODEL_URL"), os.Getenv("GOPI_LIVE_MODEL")
	if endpoint == "" || name == "" {
		t.Fatal("explicit live provider configuration required")
	}
	key := ""
	if file := os.Getenv("GOPI_LIVE_MODEL_KEY_FILE"); file != "" {
		b, e := os.ReadFile(file)
		require.NoError(t, e)
		key = strings.TrimSpace(string(b))
		require.NotEmpty(t, key)
	} else if os.Getenv("GOPI_LIVE_MODEL_KEYLESS") != "1" {
		t.Fatal("explicit credential file or keyless opt-in required")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Minute)
	defer cancel()
	cfg := ai.ModelConfig{Name: name, BaseURL: endpoint, APIKey: key, API: ai.OpenAI, MaxTokens: 512}
	model, e := ai.New(ai.Config{Model: cfg})
	require.NoError(t, e)
	path := filepath.Join(t.TempDir(), "long-live.db")
	s, db, e := durable.OpenSQLite(ctx, path)
	require.NoError(t, e)
	defer func() { db.Close() }()
	c, e := conversation.New(ctx, s, durable.ConversationSpec{ID: "long-live", Binding: "live-v1", Version: "v1", Initial: gopi.Request{System: "You are a fictional project test assistant. Preserve the stated facts and corrections. Reply concisely. Never use tools."}})
	require.NoError(t, e)
	var calls atomic.Int32
	factory := func(context.Context, durable.Task) (*gopi.Runner, durable.Options, error) {
		r, e := gopi.New(gopi.Config{Model: cfg, MaxSteps: 1, Timeout: 60 * time.Second, OnEvent: func(v gopi.Event) {
			if v.Kind == gopi.ModelObserved && v.Attempted {
				calls.Add(1)
			}
		}})
		return r, durable.Options{Binding: "live-v1"}, e
	}
	prompts := map[int]string{
		1:  "Fictional project Aster has ID AX-742 and color indigo. Remember these exact facts. Reply ACK.",
		2:  "Fictional project Birch has code BQ-915 and owner Mira. Remember these exact facts. Reply ACK.",
		11: "Correction: Aster's color is teal, not indigo. Keep its ID AX-742. Reply ACK.",
		21: "Correction: Birch's owner is Niko, not Mira. Keep code BQ-915. Reply ACK.",
		30: "Recall the original Aster ID, current Aster color, Birch code and current Birch owner. Return exactly a JSON object with string keys aster_id, aster_color, birch_code, birch_owner.",
	}
	start := time.Now()
	for i := 1; i <= 30; i++ {
		prompt := prompts[i]
		if prompt == "" {
			prompt = fmt.Sprintf("Unrelated numbered exercise %d: respond with only the word ACK. Do not change any fictional project facts.", i)
		}
		turn, e := c.Prompt(ctx, fmt.Sprint(i), gopi.Message{Role: gopi.RoleUser, Content: prompt})
		require.NoError(t, e)
		w, e := task.New(task.Config{Store: s, WorkerID: "live", Version: "v1", LeaseTTL: 30 * time.Second, Factory: factory})
		require.NoError(t, e)
		result, e := w.RunTask(ctx, turn.TaskID)
		if e != nil {
			t.Fatalf("turn %d failed: state=%s", i, result.State)
		}
		require.Equal(t, durable.Succeeded, result.State)
		if i == 10 || i == 20 {
			state, e := c.State(ctx)
			require.NoError(t, e)
			cut := len(state.Context.History) - 4
			spec := durable.CompactionSpec{ID: fmt.Sprintf("compact-%d", i), Expected: durable.ContextDigest(state), SummaryBinding: "summary-live-v1", Cut: cut, MaxOutputTokens: 2048}
			change, e := c.CompactDurable(ctx, spec, model, nil)
			if e != nil {
				t.Fatalf("compaction %d failed (unknown=%t changed=%t incomplete=%t)", i, errors.Is(e, durable.ErrUnknown), errors.Is(e, durable.ErrChanged), strings.Contains(e.Error(), "incomplete compaction summary"))
			}
			again, e := c.CompactDurable(ctx, spec, model, nil)
			require.NoError(t, e)
			require.Equal(t, change, again)
			require.NoError(t, db.Close())
			s, db, e = durable.OpenSQLite(ctx, path)
			require.NoError(t, e)
			c, e = conversation.Open(ctx, s, "long-live")
			require.NoError(t, e)
			t.Logf("%d/30 live turns, compaction and reopen passed", i)
		}
		if i == 30 {
			answer := strings.TrimSpace(result.Result.Final.Content)
			answer = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(answer, "```json"), "```"))
			var values map[string]string
			if json.Unmarshal([]byte(answer), &values) != nil {
				t.Fatal("invalid recall output format")
			}
			require.Equal(t, "AX-742", values["aster_id"])
			require.Equal(t, "teal", strings.ToLower(values["aster_color"]))
			require.Equal(t, "BQ-915", values["birch_code"])
			require.Equal(t, "Niko", values["birch_owner"])
		}
	}
	history, e := c.History(ctx)
	require.NoError(t, e)
	require.Len(t, history, 60)
	require.EqualValues(t, 30, calls.Load())
	t.Logf("30/30 live turns; two summary attempts and reopens; 4/4 recalled facts; 60 original messages; %s", time.Since(start))
}

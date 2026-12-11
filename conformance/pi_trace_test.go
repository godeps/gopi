package conformance_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/godeps/gopi/tools"
	"iter"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/task"
	"github.com/stretchr/testify/require"
)

type fixture struct {
	ID, Mode, Final, Variant string
	Rounds                   [][]string
}
type trace struct {
	ID         string   `json:"id"`
	ModelCalls int      `json:"modelCalls"`
	ToolCalls  []string `json:"toolCalls"`
	Receipts   []string `json:"receipts"`
	Final      string   `json:"final"`
	Parallel   bool     `json:"parallel"`
	ElapsedMS  float64  `json:"elapsedMS"`
}
type source struct {
	fixture fixture
	calls   int
}

func (s *source) Stream(ctx context.Context, req ai.Request) iter.Seq2[ai.StreamEvent, error] {
	return func(yield func(ai.StreamEvent, error) bool) {
		if e := ctx.Err(); e != nil {
			yield(ai.StreamEvent{}, e)
			return
		}
		if s.calls >= len(s.fixture.Rounds) {
			yield(ai.StreamEvent{}, fmt.Errorf("unexpected model call"))
			return
		}
		round := s.fixture.Rounds[s.calls]
		s.calls++
		m := gopi.Message{Role: gopi.RoleAssistant}
		if len(round) == 0 {
			m.Content = s.fixture.Final
		}
		for i, value := range round {
			var v any = value
			name := "echo"
			if s.fixture.Variant == "unknown-tool" {
				name = "missing"
			}
			if s.fixture.Variant == "invalid-args" {
				v = map[string]bool{"nested": true}
			}
			raw, _ := json.Marshal(map[string]any{"value": v})
			m.ToolCalls = append(m.ToolCalls, gopi.ToolCall{Index: i, ID: fmt.Sprintf("call-%d-%d", s.calls, i), Type: "function", Function: gopi.Function{Name: name, Arguments: string(raw)}})
		}
		yield(ai.StreamEvent{Type: ai.Done, Final: &m}, nil)
	}
}
func TestPinnedPiBehaviorFixtures(t *testing.T) {
	raw, e := os.ReadFile("pi/fixtures.json")
	require.NoError(t, e)
	var fixtures []fixture
	require.NoError(t, json.Unmarshal(raw, &fixtures))
	var traces []trace
	for _, f := range fixtures {
		t.Run(f.ID, func(t *testing.T) {
			s := &source{fixture: f}
			store, db, e := durable.OpenSQLite(t.Context(), filepath.Join(t.TempDir(), "trace.db"))
			require.NoError(t, e)
			defer db.Close()
			var mu sync.Mutex
			active, maxConcurrent := 0, 0
			calls := []string{}
			execute := func(ctx context.Context, _ durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
				var args struct{ Value string }
				if e := json.Unmarshal(in.Args, &args); e != nil {
					return gopi.ToolResult{}, e
				}
				mu.Lock()
				active++
				maxConcurrent = max(maxConcurrent, active)
				calls = append(calls, args.Value)
				mu.Unlock()
				delay := 5 * time.Millisecond
				if args.Value == "first" {
					delay = 20 * time.Millisecond
				}
				select {
				case <-time.After(delay):
				case <-ctx.Done():
					return gopi.ToolResult{}, ctx.Err()
				}
				mu.Lock()
				active--
				mu.Unlock()
				if f.Variant == "failed-tool" {
					return gopi.ToolResult{Failed: true}, nil
				}
				return gopi.ToolResult{Content: args.Value}, nil
			}
			req := gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "fixture"}}, Tools: []gopi.Tool{{Name: "echo", InputSchema: json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}`)}}}
			registry, e := tools.New([]tools.Registration{{Definition: req.Tools[0], Validate: func(raw json.RawMessage) error {
				var v map[string]json.RawMessage
				if json.Unmarshal(raw, &v) != nil || len(v) != 1 {
					return errors.New("invalid args")
				}
				var text string
				if json.Unmarshal(v["value"], &text) != nil {
					return errors.New("invalid value")
				}
				return nil
			}, Invoke: execute}}, func(context.Context, durable.ToolRef, gopi.ToolIntent) (bool, error) {
				return f.Variant != "blocked-tool", nil
			})
			require.NoError(t, e)
			_, e = task.SubmitAgent(t.Context(), store, durable.TaskSpec{ID: f.ID, Binding: "fixture", Version: "v1"}, req)
			require.NoError(t, e)
			worker, e := task.New(task.Config{Store: store, WorkerID: "worker", Version: "v1", LeaseTTL: 10 * time.Second, Factory: func(context.Context, durable.Task) (*gopi.Runner, durable.Options, error) {
				r, e := gopi.New(gopi.Config{Source: s})
				o := durable.Options{Binding: "fixture", Execute: registry.Execute}
				if f.Mode == "parallel" {
					o.MaxParallel = 3
					o.ParallelRead = func(context.Context, durable.ToolRef, gopi.ToolIntent) (bool, error) { return true, nil }
				}
				return r, o, e
			}})
			require.NoError(t, e)
			start := time.Now()
			out, e := worker.RunTask(t.Context(), f.ID)
			require.NoError(t, e)
			require.Equal(t, durable.Succeeded, out.State)
			elapsed := float64(time.Since(start)) / float64(time.Millisecond)
			receipts := []string{}
			for _, m := range out.Result.Messages {
				if m.Role == gopi.RoleTool {
					content := m.Content
					if content == "host declined or could not complete the action" {
						content = "<error>"
					}
					receipts = append(receipts, content)
				}
			}
			expected := []string{}
			for _, r := range f.Rounds {
				expected = append(expected, r...)
			}
			if f.Variant != "" {
				expected = []string{"<error>"}
			}
			require.Equal(t, expected, receipts)
			require.Equal(t, len(f.Rounds), s.calls)
			require.Equal(t, f.Final, out.Result.Final.Content)
			require.Equal(t, f.Mode == "parallel", maxConcurrent > 1)
			sort.Strings(calls)
			traces = append(traces, trace{ID: f.ID, ModelCalls: s.calls, ToolCalls: calls, Receipts: receipts, Final: out.Result.Final.Content, Parallel: maxConcurrent > 1, ElapsedMS: elapsed})
		})
	}
	if path := os.Getenv("GOPI_PI_TRACE_OUTPUT"); path != "" {
		b, e := json.MarshalIndent(traces, "", "  ")
		require.NoError(t, e)
		require.NoError(t, os.WriteFile(path, b, 0600))
	}
	if path := os.Getenv("GOPI_PI_UPSTREAM_TRACE"); path != "" {
		b, e := os.ReadFile(path)
		require.NoError(t, e)
		var upstream []trace
		require.NoError(t, json.Unmarshal(b, &upstream))
		require.Len(t, upstream, len(traces))
		for i := range traces {
			upstream[i].ElapsedMS = 0
			traces[i].ElapsedMS = 0
			require.Equal(t, upstream[i], traces[i])
		}
	}
}

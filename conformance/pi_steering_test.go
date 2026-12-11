package conformance_test

import (
	"context"
	"encoding/json"
	"iter"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/durable"
	"github.com/stretchr/testify/require"
)

type steeringTrace struct {
	ModelCalls         int      `json:"modelCalls"`
	Tools              []string `json:"tools"`
	SteeringAfterBatch bool     `json:"steeringAfterBatch"`
	Final              string   `json:"final"`
}
type steeringSource struct{ trace *steeringTrace }

func (s steeringSource) Stream(_ context.Context, req ai.Request) iter.Seq2[ai.StreamEvent, error] {
	return func(yield func(ai.StreamEvent, error) bool) {
		s.trace.ModelCalls++
		m := gopi.Message{Role: gopi.RoleAssistant}
		if s.trace.ModelCalls == 1 {
			m.ToolCalls = []gopi.ToolCall{{ID: "call-0", Function: gopi.Function{Name: "echo", Arguments: `{"value":"first"}`}}, {ID: "call-1", Function: gopi.Function{Name: "echo", Arguments: `{"value":"second"}`}}}
		} else {
			for _, v := range req.History {
				if v.Role == gopi.RoleUser && strings.Contains(v.Content, `["interrupt"]`) {
					s.trace.SteeringAfterBatch = len(s.trace.Tools) == 2
				}
			}
			m.Content = "done"
		}
		yield(ai.StreamEvent{Type: ai.Done, Final: &m}, nil)
	}
}
func TestPinnedPiSteeringBoundary(t *testing.T) {
	ctx := t.Context()
	s, db, e := durable.OpenSQLite(ctx, filepath.Join(t.TempDir(), "steering.db"))
	require.NoError(t, e)
	defer db.Close()
	tr := steeringTrace{}
	var cp *durable.Run
	cp, e = s.Open(ctx, "run", durable.Options{Binding: "fixture", Execute: func(ctx context.Context, _ durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
		var a struct{ Value string }
		if e := json.Unmarshal(in.Args, &a); e != nil {
			return gopi.ToolResult{}, e
		}
		tr.Tools = append(tr.Tools, a.Value)
		if len(tr.Tools) == 1 {
			if e := cp.EnqueueSteering(ctx, "guide", "interrupt"); e != nil {
				return gopi.ToolResult{}, e
			}
		}
		return gopi.ToolResult{Content: a.Value}, nil
	}})
	require.NoError(t, e)
	r, e := gopi.New(gopi.Config{Source: steeringSource{trace: &tr}})
	require.NoError(t, e)
	req := gopi.Request{History: []gopi.Message{{Role: gopi.RoleUser, Content: "start"}}, Tools: []gopi.Tool{{Name: "echo", InputSchema: json.RawMessage(`{"type":"object"}`)}}}
	out, e := r.RunDetailed(ctx, req, cp)
	require.NoError(t, e)
	tr.Final = out.Final.Content
	require.Equal(t, steeringTrace{ModelCalls: 2, Tools: []string{"first", "second"}, SteeringAfterBatch: true, Final: "done"}, tr)
	if p := os.Getenv("GOPI_PI_STEERING_TRACE"); p != "" {
		b, e := os.ReadFile(p)
		require.NoError(t, e)
		var upstream steeringTrace
		require.NoError(t, json.Unmarshal(b, &upstream))
		require.Equal(t, upstream, tr)
	}
	// Replay the same admitted request; source and executor must not run again.
	again, e := r.RunDetailed(ctx, req, cp)
	require.NoError(t, e)
	require.Equal(t, out, again)
	require.Equal(t, 2, tr.ModelCalls)
	require.Len(t, tr.Tools, 2)
}

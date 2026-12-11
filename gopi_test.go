package gopi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fixtureCheckpoints struct {
	steps    map[int]ModelStep
	requests map[int]string
	results  map[[2]int]ToolResult
	calls    int
	stop     bool
}

func (c *fixtureCheckpoints) Model(ctx context.Context, i int, raw json.RawMessage, f func(context.Context) (ModelStep, error)) (ModelStep, error) {
	if s, ok := c.steps[i]; ok {
		if c.requests[i] != string(raw) {
			return ModelStep{}, errors.New("request changed")
		}
		return s, nil
	}
	s, err := f(ctx)
	if err == nil {
		c.steps[i] = s
		c.requests[i] = string(raw)
	}
	return s, err
}
func (c *fixtureCheckpoints) Tool(_ context.Context, s, i int) (ToolResult, error) {
	if _, ok := c.steps[s]; !ok {
		return ToolResult{}, errors.New("uncommitted intent")
	}
	k := [2]int{s, i}
	if v, ok := c.results[k]; ok {
		return v, nil
	}
	if c.stop {
		return ToolResult{}, errors.New("interrupted")
	}
	c.calls++
	v := ToolResult{Content: "receipt-123"}
	c.results[k] = v
	return v, nil
}
func newFixture() *fixtureCheckpoints {
	return &fixtureCheckpoints{steps: map[int]ModelStep{}, requests: map[int]string{}, results: map[[2]int]ToolResult{}}
}
func TestDurableReplay(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var req struct {
			Messages []struct{ Role, Content string }
			Tools    []struct {
				Function struct{ Parameters json.RawMessage }
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
		}
		if len(req.Tools) != 1 || !strings.Contains(string(req.Tools[0].Function.Parameters), `"additionalProperties":false`) {
			t.Error("tool schema lost")
		}
		w.Header().Set("Content-Type", "application/json")
		if len(req.Messages) > 0 && req.Messages[len(req.Messages)-1].Role == "tool" {
			if req.Messages[len(req.Messages)-1].Content != "receipt-123" {
				t.Error("missing tool result")
			}
			fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"done"},"finish_reason":"stop"}]}`)
			return
		}
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","tool_calls":[{"id":"a","type":"function","function":{"name":"write_note","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`)
	}))
	defer server.Close()
	runner, err := New(Config{Model: ModelConfig{Name: "fixture", BaseURL: server.URL, API: OpenAI}})
	if err != nil {
		t.Fatal(err)
	}
	req := Request{History: []Message{{Role: RoleUser, Content: "test"}}, Tools: []Tool{{Name: "write_note", InputSchema: json.RawMessage(`{"type":"object","additionalProperties":false}`)}}}
	cp := newFixture()
	cp.stop = true
	if _, err = runner.Run(t.Context(), req, cp); err == nil {
		t.Fatal("expected interruption")
	}
	if requests != 1 || cp.calls != 0 {
		t.Fatal("incorrect first dispatch")
	}
	cp.stop = false
	if got, err := runner.Run(t.Context(), req, cp); err != nil || got != "done" {
		t.Fatalf("resume %q %v", got, err)
	}
	if got, err := runner.Run(t.Context(), req, cp); err != nil || got != "done" {
		t.Fatalf("replay %q %v", got, err)
	}
	if requests != 2 || cp.calls != 1 {
		t.Fatalf("replayed external effects: models=%d tools=%d", requests, cp.calls)
	}
}
func TestInterruptedStreamNotCommitted(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\"partial\"}}]}\n\n")
	}))
	defer server.Close()
	runner, err := New(Config{Model: ModelConfig{Name: "fixture", BaseURL: server.URL}, Stream: true})
	if err != nil {
		t.Fatal(err)
	}
	cp := newFixture()
	if _, err := runner.Run(t.Context(), Request{}, cp); err == nil {
		t.Fatal("partial stream committed")
	}
	if len(cp.steps) != 0 || requests != 1 {
		t.Fatal("partial stream saved or retried")
	}
}
func TestNoImplicitRedirectOrRetry(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.Header().Set("Location", "/redirected")
		w.WriteHeader(307)
	}))
	defer server.Close()
	runner, _ := New(Config{Model: ModelConfig{Name: "fixture", BaseURL: server.URL}})
	if _, err := runner.Run(t.Context(), Request{}, newFixture()); err == nil {
		t.Fatal("redirect accepted")
	}
	if requests != 1 {
		t.Fatalf("unexpected calls %d", requests)
	}
}

func TestDetailedReplayEventsAndUsage(t *testing.T) {
	var observed []Event
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		fmt.Fprint(w, `{"choices":[{"message":{"role":"assistant","content":"complete"},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":2,"total_tokens":12}}`)
	}))
	defer server.Close()
	runner, err := New(Config{Model: ModelConfig{Name: "fixture", BaseURL: server.URL}, OnEvent: func(e Event) { observed = append(observed, e) }})
	if err != nil {
		t.Fatal(err)
	}
	cp := newFixture()
	for i := 0; i < 2; i++ {
		result, err := runner.RunDetailed(t.Context(), Request{History: []Message{{Role: RoleUser, Content: "hello"}}}, cp)
		if err != nil || result.Final == nil || result.Final.Content != "complete" || result.ModelSteps != 1 || len(result.Messages) != 1 || result.Usage.ReportedSteps != 1 || result.Usage.InputTokens != 10 {
			t.Fatalf("result: %+v %v", result, err)
		}
	}
	if requests != 1 || len(observed) != 6 || observed[1].Kind != ModelObserved || !observed[1].Attempted || observed[4].Attempted || observed[5].Kind != RunCompleted {
		t.Fatalf("events=%+v requests=%d", observed, requests)
	}
}

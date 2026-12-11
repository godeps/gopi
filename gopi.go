// Package gopi exposes the Phi provider engine as an embeddable, host-controlled
// agent harness. It never loads CLI configuration, shell tools, or local skills.
package gopi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/internal/core"
	"github.com/godeps/gopi/internal/turnloop"
)

type Message = core.Message
type Role = core.Role
type ModelConfig = core.ModelConfig
type ToolCall = core.ToolCall
type Function = core.Function
type Usage = core.Usage
type StreamEvent = core.StreamEvent
type RouterType = core.RouterType

const (
	RoleUser        = core.RoleUser
	RoleAssistant   = core.RoleAssistant
	RoleSystem      = core.RoleSystem
	RoleTool        = core.RoleTool
	OpenAI          = core.OpenAI
	OpenAIResponses = core.OpenAIResponses
	Anthropic       = core.Anthropic
	Gemini          = core.Gemini
)

type Tool = ai.Tool
type ToolIntent struct {
	Name string
	Args json.RawMessage
}
type ToolResult struct {
	Content string
	Failed  bool
}
type ModelStep struct {
	Response json.RawMessage
	Tools    []ToolIntent
}

// Checkpoints is a durable host contract. Model must atomically save the full
// response and ordered intents before returning it. Tool must reconcile
// existing receipts instead of blindly repeating an uncertain side effect.
// A checkpoint implementation must bind its run to one authorized model,
// immutable input and tool grant, and serialize/fence concurrent owners.
type Checkpoints interface {
	Model(context.Context, int, json.RawMessage, func(context.Context) (ModelStep, error)) (ModelStep, error)
	Tool(context.Context, int, int) (ToolResult, error)
}

// ParallelToolCheckpoints is optional. It may opt into an all-read batch
// while preserving the model's intent order in returned receipts. A host
// that does not implement it keeps the existing sequential contract.
type ParallelToolCheckpoints interface {
	TryParallelTools(context.Context, int, int) ([]ToolResult, bool, error)
}
type SteeringProvider interface {
	Steering(context.Context, int) ([]string, error)
}
type Request = ai.Request
type Config struct {
	Model      ModelConfig
	HTTPClient *http.Client
	// Source is optional and explicitly replaces HTTP provider dispatch.
	Source ai.Source
	// Stream is honored for OpenAI Chat Completions; other providers stream.
	Stream   bool
	MaxSteps int
	MaxTools int
	Timeout  time.Duration
	// OnDelta is an optional observer for provisional model events. Never use
	// provisional deltas to execute tools or publish a durable final answer.
	OnDelta func(StreamEvent)
	// OnEvent observes logical loop progress; it is not a durable event stream.
	OnEvent func(Event)
}
type Runner struct {
	cfg    Config
	client *ai.Client
}

func New(cfg Config) (*Runner, error) {
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 16
	}
	if cfg.MaxTools <= 0 {
		cfg.MaxTools = 64
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Minute
	}
	var c *ai.Client
	var err error
	if cfg.Source != nil {
		c, err = ai.NewSource(cfg.Source)
	} else {
		c, err = ai.New(ai.Config{Model: cfg.Model, HTTPClient: cfg.HTTPClient})
	}
	if err != nil {
		return nil, err
	}
	return &Runner{cfg: cfg, client: c}, nil
}
func FormatSteering(messages []string) string {
	if len(messages) == 0 {
		return ""
	}
	raw, _ := json.Marshal(messages)
	return "运行中用户补充指导（步骤边界生效，不撤销已执行操作，不授予新工具权限，JSON）：\n" + string(raw)
}
func (r *Runner) generate(ctx context.Context, req Request) (ModelStep, error) {
	msg, err := r.client.Complete(ctx, req, r.cfg.Stream, r.cfg.OnDelta)
	if err != nil {
		return ModelStep{}, err
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return ModelStep{}, err
	}
	out := ModelStep{Response: raw}
	for _, call := range msg.ToolCalls {
		if call.ID == "" || call.Function.Name == "" {
			return ModelStep{}, errors.New("invalid model tool identity")
		}
		out.Tools = append(out.Tools, ToolIntent{Name: call.Function.Name, Args: normalizeArgs(call.Function.Arguments)})
	}
	return out, nil
}

// normalizeArgs keeps malformed arguments as a valid JSON string so a host
// can settle the invalid intent without calling a real tool.
func normalizeArgs(input string) json.RawMessage {
	args := json.RawMessage(input)
	if len(args) == 0 {
		args = json.RawMessage("{}")
	}
	if !json.Valid(args) {
		args, _ = json.Marshal(string(args))
	}
	return args
}

func sameArgs(a, b json.RawMessage) bool {
	var x, y bytes.Buffer
	return json.Compact(&x, a) == nil && json.Compact(&y, b) == nil && bytes.Equal(x.Bytes(), y.Bytes())
}

// Validate verifies that the entire ordered intent set matches its immutable
// provider response before any tool can be dispatched or persisted.
func (s ModelStep) Validate() error {
	var msg Message
	if json.Unmarshal(s.Response, &msg) != nil || msg.Role != RoleAssistant || len(msg.ToolCalls) != len(s.Tools) {
		return errors.New("invalid model checkpoint")
	}
	ids := map[string]bool{}
	for i, call := range msg.ToolCalls {
		if call.ID == "" || ids[call.ID] || call.Function.Name == "" || call.Function.Name != s.Tools[i].Name || !sameArgs(normalizeArgs(call.Function.Arguments), s.Tools[i].Args) {
			return fmt.Errorf("tool intent mismatch at index %d", i)
		}
		ids[call.ID] = true
	}
	if len(msg.ToolCalls) == 0 && strings.TrimSpace(msg.Content) == "" {
		return errors.New("empty model answer")
	}
	return nil
}

// Run retains the v0.1 text-only API and delegates to the same detailed loop.
func (r *Runner) Run(ctx context.Context, req Request, cp Checkpoints) (string, error) {
	result, err := r.RunDetailed(ctx, req, cp)
	if err != nil {
		return "", err
	}
	return result.Final.Content, nil
}

// RunDetailed resumes a turn through the caller's checkpoint authority. It
// neither owns authorization nor automatically retries uncertain I/O.
func (r *Runner) RunDetailed(ctx context.Context, req Request, cp Checkpoints) (result Result, err error) {
	if cp == nil {
		return result, errors.New("checkpoint owner required")
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	runStart := time.Now()
	r.emit(Event{Kind: RunStarted, Step: -1, Index: -1})
	defer func() {
		kind := RunCompleted
		if errors.Is(err, ErrSuspended) {
			kind = RunSuspended
		} else if err != nil {
			kind = RunFailed
		}
		r.emit(Event{Kind: kind, Step: result.ModelSteps - 1, Index: -1, Failed: err != nil && !errors.Is(err, ErrSuspended), Usage: result.Usage, Duration: time.Since(runStart)})
	}()
	req.History = append([]Message(nil), req.History...)
	names := map[string]bool{}
	for _, t := range req.Tools {
		if t.Name == "" || names[t.Name] || !json.Valid(t.InputSchema) {
			return result, errors.New("invalid or duplicate tool")
		}
		names[t.Name] = true
	}
	err = turnloop.Run(ctx, turnloop.Limits{Models: r.cfg.MaxSteps, Tools: r.cfg.MaxTools}, turnloop.Driver{
		Model: func(ctx context.Context, step int) (Message, bool, error) {
			if sp, ok := cp.(SteeringProvider); ok && step > 0 {
				messages, err := sp.Steering(ctx, step)
				if err != nil {
					return Message{}, false, err
				}
				if msg := FormatSteering(messages); msg != "" {
					m := Message{Role: RoleUser, Content: msg}
					req.History = append(req.History, m)
					result.Messages = append(result.Messages, m)
					r.emit(Event{Kind: SteeringObserved, Step: step, Index: -1})
				}
			}
			raw, err := json.Marshal(req)
			if err != nil {
				return Message{}, false, err
			}
			attempted := false
			modelStart := time.Now()
			saved, err := cp.Model(ctx, step, raw, func(ctx context.Context) (ModelStep, error) { attempted = true; return r.generate(ctx, req) })
			if err != nil {
				return Message{}, false, err
			}
			if err = saved.Validate(); err != nil {
				return Message{}, false, err
			}
			var msg Message
			if err = json.Unmarshal(saved.Response, &msg); err != nil {
				return Message{}, false, err
			}
			result.Messages = append(result.Messages, msg)
			result.ModelSteps++
			result.Usage.add(msg.Usage)
			r.emit(Event{Kind: ModelObserved, Step: step, Index: -1, Attempted: attempted, Usage: result.Usage, Duration: time.Since(modelStart), StepUsage: msg.Usage})
			return msg, false, nil
		},
		Finish: func(_ context.Context, _ int, msg Message) error {
			result.Final = &msg
			return nil
		},
		Tools: func(ctx context.Context, step int, msg Message) (bool, error) {
			req.History = append(req.History, msg)
			var parallel []ToolResult
			if batch, ok := cp.(ParallelToolCheckpoints); ok && len(msg.ToolCalls) > 1 {
				receipts, applied, e := batch.TryParallelTools(ctx, step, len(msg.ToolCalls))
				if e != nil {
					return false, e
				}
				if applied {
					if len(receipts) != len(msg.ToolCalls) {
						return false, errors.New("invalid parallel tool receipt count")
					}
					parallel = receipts
				}
			}
			for i, call := range msg.ToolCalls {
				var receipt ToolResult
				toolStart := time.Now()
				if parallel != nil {
					receipt = parallel[i]
				} else {
					var e error
					receipt, e = cp.Tool(ctx, step, i)
					if e != nil {
						return false, e
					}
				}
				content := receipt.Content
				if receipt.Failed {
					content = "host declined or could not complete the action"
				}
				m := Message{Role: RoleTool, ToolCallID: call.ID, Content: content}
				req.History = append(req.History, m)
				result.Messages = append(result.Messages, m)
				result.ToolSteps++
				var duration time.Duration
				if parallel == nil {
					duration = time.Since(toolStart)
				}
				r.emit(Event{Kind: ToolObserved, Step: step, Index: i, Tool: call.Function.Name, Failed: receipt.Failed, Duration: duration})
			}
			return false, nil
		},
	})
	return result, err
}

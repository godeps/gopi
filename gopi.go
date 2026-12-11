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
	"net/url"
	"strings"
	"time"

	"github.com/godeps/gopi/internal/core"
	"github.com/godeps/gopi/internal/llm"
	"github.com/godeps/gopi/internal/llm/client"
	"github.com/godeps/gopi/internal/llm/openai"
	"github.com/godeps/gopi/internal/util"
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

type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}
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
type SteeringProvider interface {
	Steering(context.Context, int) ([]string, error)
}
type Request struct {
	System  string
	History []Message
	Tools   []Tool
}
type Config struct {
	Model      ModelConfig
	HTTPClient *http.Client
	// Stream is honored for OpenAI Chat Completions; other providers stream.
	Stream   bool
	MaxSteps int
	MaxTools int
	Timeout  time.Duration
	// OnDelta is an optional observer for provisional model events. Never use
	// provisional deltas to execute tools or publish a durable final answer.
	OnDelta func(StreamEvent)
}
type Runner struct{ cfg Config }

func New(cfg Config) (*Runner, error) {
	u, err := url.Parse(cfg.Model.BaseURL)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSpace(cfg.Model.Name) == "" {
		return nil, errors.New("invalid model configuration")
	}
	if cfg.MaxSteps <= 0 {
		cfg.MaxSteps = 16
	}
	if cfg.MaxTools <= 0 {
		cfg.MaxTools = 64
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 3 * time.Minute
	}
	// The caller owns outbound network policy. Never mutate a shared client.
	if cfg.HTTPClient == nil {
		cfg.HTTPClient = util.DefaultHTTPClient()
	}
	hc := *cfg.HTTPClient
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cfg.HTTPClient = &hc
	return &Runner{cfg: cfg}, nil
}
func FormatSteering(messages []string) string {
	if len(messages) == 0 {
		return ""
	}
	raw, _ := json.Marshal(messages)
	return "运行中用户补充指导（步骤边界生效，不撤销已执行操作，不授予新工具权限，JSON）：\n" + string(raw)
}
func (r *Runner) generate(ctx context.Context, req Request) (ModelStep, error) {
	tools := make([]core.ToolDefinition, 0, len(req.Tools))
	for _, t := range req.Tools {
		var p core.FunctionParameters
		if t.Name == "" || json.Unmarshal(t.InputSchema, &p) != nil {
			return ModelStep{}, errors.New("invalid tool schema")
		}
		p.Raw = append(json.RawMessage(nil), t.InputSchema...)
		tools = append(tools, core.ToolDefinition{Name: t.Name, Description: t.Description, Params: &p})
	}
	ctx = llm.SingleAttempt(ctx)
	var msg *Message
	if !r.cfg.Stream && (r.cfg.Model.API == OpenAI || r.cfg.Model.API == "") {
		wire := openai.BuildRequest(r.cfg.Model, req.System, req.History, tools)
		wire.MaxTokens = r.cfg.Model.MaxTokens
		m, err := openai.Complete(ctx, r.cfg.HTTPClient, r.cfg.Model, wire)
		if err != nil {
			return ModelStep{}, err
		}
		msg = &m
	} else {
		c := client.NewClientWithHTTPClient(r.cfg.Model, client.Hooks{}, tools, req.System, r.cfg.HTTPClient)
		for event, err := range c.Stream(ctx, req.History) {
			if err != nil {
				return ModelStep{}, err
			}
			if event.Type == core.StreamEventTypeError {
				return ModelStep{}, errors.New("model stream failed")
			}
			if event.Type == core.StreamEventTypeDelta && r.cfg.OnDelta != nil {
				r.cfg.OnDelta(event)
			}
			if event.Type == core.StreamEventTypeDone && event.Final != nil {
				msg = event.Final
				break
			}
		}
	}
	if msg == nil || msg.Role != RoleAssistant || (strings.TrimSpace(msg.Content) == "" && len(msg.ToolCalls) == 0) {
		return ModelStep{}, errors.New("model produced no complete answer")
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
		args := normalizeArgs(call.Function.Arguments)
		out.Tools = append(out.Tools, ToolIntent{Name: call.Function.Name, Args: args})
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

// Run resumes a turn by asking the checkpoint owner for every model step and
// ordered tool receipt. It does not own user identity, storage or authorization.
func (r *Runner) Run(ctx context.Context, req Request, cp Checkpoints) (string, error) {
	if cp == nil {
		return "", errors.New("checkpoint owner required")
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.Timeout)
	defer cancel()
	req.History = append([]Message(nil), req.History...)
	names := map[string]bool{}
	for _, t := range req.Tools {
		if t.Name == "" || names[t.Name] || !json.Valid(t.InputSchema) {
			return "", errors.New("invalid or duplicate tool")
		}
		names[t.Name] = true
	}
	remaining := r.cfg.MaxTools
	for step := 0; step < r.cfg.MaxSteps; step++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if sp, ok := cp.(SteeringProvider); ok && step > 0 {
			messages, err := sp.Steering(ctx, step)
			if err != nil {
				return "", err
			}
			if msg := FormatSteering(messages); msg != "" {
				req.History = append(req.History, Message{Role: RoleUser, Content: msg})
			}
		}
		raw, err := json.Marshal(req)
		if err != nil {
			return "", err
		}
		saved, err := cp.Model(ctx, step, raw, func(ctx context.Context) (ModelStep, error) { return r.generate(ctx, req) })
		if err != nil {
			return "", err
		}
		if err := saved.Validate(); err != nil {
			return "", err
		}
		var msg Message
		if err := json.Unmarshal(saved.Response, &msg); err != nil {
			return "", err
		}
		if len(msg.ToolCalls) == 0 {
			return msg.Content, nil
		}
		if len(msg.ToolCalls) > remaining {
			return "", errors.New("tool budget exhausted")
		}
		remaining -= len(msg.ToolCalls)
		req.History = append(req.History, msg)
		for i, call := range msg.ToolCalls {
			result, err := cp.Tool(ctx, step, i)
			if err != nil {
				return "", err
			}
			content := result.Content
			if result.Failed {
				content = "host declined or could not complete the action"
			}
			req.History = append(req.History, Message{Role: RoleTool, ToolCallID: call.ID, Content: content})
		}
	}
	return "", errors.New("model step budget exhausted")
}

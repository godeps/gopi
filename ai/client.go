// Package ai exposes the provider-neutral model API independently of the agent
// loop. Clients are explicitly configured and never discover CLI credentials.
package ai

import (
	"context"
	"encoding/json"
	"errors"
	"iter"
	"net/http"
	"net/url"
	"strings"

	"github.com/godeps/gopi/internal/core"
	"github.com/godeps/gopi/internal/llm"
	"github.com/godeps/gopi/internal/llm/client"
	"github.com/godeps/gopi/internal/llm/openai"
	"github.com/godeps/gopi/internal/util"
)

type (
	Message             = core.Message
	Role                = core.Role
	ModelConfig         = core.ModelConfig
	ToolCall            = core.ToolCall
	Function            = core.Function
	Image               = core.Image
	Usage               = core.Usage
	PromptTokensDetails = core.PromptTokensDetails
	ProviderState       = core.ProviderState
	ProviderData        = core.ProviderData
	Provider            = core.Provider
	RouterType          = core.RouterType
	ThinkConfig         = core.ThinkConfig
	ThinkMode           = core.ThinkMode
	RequestParameters   = core.RequestParameters
	StreamEvent         = core.StreamEvent
	StreamDelta         = core.StreamDelta
	StreamEventType     = core.StreamEventType
	CompactRequest      = llm.CompactRequest
	CompactResult       = llm.CompactResult
	Compactor           = llm.Compactor
)

const (
	RoleUser        = core.RoleUser
	RoleAssistant   = core.RoleAssistant
	RoleSystem      = core.RoleSystem
	RoleTool        = core.RoleTool
	OpenAI          = core.OpenAI
	OpenAIResponses = core.OpenAIResponses
	Anthropic       = core.Anthropic
	Gemini          = core.Gemini
	Off             = core.Off
	Minimal         = core.Minimal
	Low             = core.Low
	Medium          = core.Medium
	High            = core.High
	XHigh           = core.XHigh
	Max             = core.Max
	Delta           = core.StreamEventTypeDelta
	Done            = core.StreamEventTypeDone
	Error           = core.StreamEventTypeError
)

type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}
type Request struct {
	System  string
	History []Message
	Tools   []Tool
}
type Config struct {
	Model      ModelConfig
	HTTPClient *http.Client
}

// Source is an explicitly installed model implementation. Its stream must
// perform one attempt and end with an assistant Done event.
type Source interface {
	Stream(context.Context, Request) iter.Seq2[StreamEvent, error]
}
type Client struct {
	model  ModelConfig
	http   *http.Client
	source Source
}

// NewSource installs a caller-owned implementation without endpoint discovery.
func NewSource(source Source) (*Client, error) {
	if source == nil {
		return nil, errors.New("explicit model source required")
	}
	return &Client{source: source}, nil
}

// New copies JSON-valued model parameters and the caller's client. The
// transport remains caller-owned. Redirects are forbidden to keep requests
// and credentials bound to the configured endpoint.
func New(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.Model.BaseURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || strings.TrimSpace(cfg.Model.Name) == "" {
		return nil, errors.New("invalid model configuration")
	}
	switch cfg.Model.API {
	case "", OpenAI, OpenAIResponses, Anthropic, Gemini:
	default:
		return nil, errors.New("unsupported model protocol")
	}
	data, err := json.Marshal(cfg.Model)
	if err != nil {
		return nil, errors.New("model parameters must be JSON serializable")
	}
	var model ModelConfig
	if err = json.Unmarshal(data, &model); err != nil {
		return nil, errors.New("invalid model parameters")
	}
	hc := cfg.HTTPClient
	if hc == nil {
		hc = util.DefaultHTTPClient()
	}
	copy := *hc
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &Client{model: model, http: &copy}, nil
}

func definitions(req Request) ([]core.ToolDefinition, error) {
	out := make([]core.ToolDefinition, 0, len(req.Tools))
	seen := map[string]bool{}
	for _, t := range req.Tools {
		var p core.FunctionParameters
		if t.Name == "" || seen[t.Name] || json.Unmarshal(t.InputSchema, &p) != nil {
			return nil, errors.New("invalid or duplicate tool schema")
		}
		seen[t.Name] = true
		p.Raw = append(json.RawMessage(nil), t.InputSchema...)
		out = append(out, core.ToolDefinition{Name: t.Name, Description: t.Description, Params: &p})
	}
	return out, nil
}

func completeMessage(m *Message) error {
	if m == nil || m.Role != RoleAssistant || (strings.TrimSpace(m.Content) == "" && len(m.ToolCalls) == 0) {
		return errors.New("model produced no complete answer")
	}
	return nil
}

// Stream performs one provider attempt. A partial response never becomes a
// completed message. Consumers must distinguish Delta from Done.
func (c *Client) Stream(ctx context.Context, req Request) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		tools, err := definitions(req)
		if err != nil {
			yield(StreamEvent{}, err)
			return
		}
		var stream iter.Seq2[StreamEvent, error]
		if c.source != nil {
			stream = c.source.Stream(llm.SingleAttempt(ctx), req)
			if stream == nil {
				yield(StreamEvent{}, errors.New("model source returned no stream"))
				return
			}
		} else {
			transport := client.NewClientWithHTTPClient(c.model, client.Hooks{}, tools, req.System, c.http)
			stream = transport.Stream(llm.SingleAttempt(ctx), req.History)
		}
		for ev, err := range stream {
			if err != nil {
				yield(StreamEvent{}, err)
				return
			}
			if ev.Type == Error {
				yield(StreamEvent{}, errors.New("model stream failed"))
				return
			}
			if ev.Type == Done {
				if err = completeMessage(ev.Final); err != nil {
					yield(StreamEvent{}, err)
					return
				}
				yield(ev, nil)
				return
			}
			if !yield(ev, nil) {
				return
			}
		}
		yield(StreamEvent{}, errors.New("model produced no complete answer"))
	}
}

// Complete returns the full assistant message, including provider replay data
// and usage. Non-streaming is supported for Chat Completions; other providers
// use their native streaming transport. onDelta sees provisional output only.
func (c *Client) Complete(ctx context.Context, req Request, stream bool, onDelta func(StreamEvent)) (Message, error) {
	if c.source == nil && !stream && (c.model.API == OpenAI || c.model.API == "") {
		tools, err := definitions(req)
		if err != nil {
			return Message{}, err
		}
		wire := openai.BuildRequest(c.model, req.System, req.History, tools)
		wire.MaxTokens = c.model.MaxTokens
		msg, err := openai.Complete(llm.SingleAttempt(ctx), c.http, c.model, wire)
		if err != nil {
			return Message{}, err
		}
		if err = completeMessage(&msg); err != nil {
			return Message{}, err
		}
		return msg, nil
	}
	for ev, err := range c.Stream(ctx, req) {
		if err != nil {
			return Message{}, err
		}
		if ev.Type == Delta && onDelta != nil {
			onDelta(ev)
		}
		if ev.Type == Done {
			return *ev.Final, nil
		}
	}
	return Message{}, errors.New("model produced no complete answer")
}

// Compact is a single explicit model call. The caller must not persist a
// truncated result or repeat an ambiguous billed request without reconciliation.
func (c *Client) Compact(ctx context.Context, req CompactRequest) (CompactResult, error) {
	if c.source != nil {
		if compact, ok := c.source.(Compactor); ok {
			return compact.Compact(llm.SingleAttempt(ctx), req)
		}
		return CompactResult{}, errors.New("model source does not support explicit compaction")
	}
	transport := client.NewClientWithHTTPClient(c.model, client.Hooks{}, nil, "", c.http)
	return transport.Compact(llm.SingleAttempt(ctx), req)
}

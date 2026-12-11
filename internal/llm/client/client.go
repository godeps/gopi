package client

import (
	"context"
	"iter"
	"net/http"

	"github.com/godeps/gopi/internal/core"
	"github.com/godeps/gopi/internal/llm"
	"github.com/godeps/gopi/internal/llm/anthropic"
	"github.com/godeps/gopi/internal/llm/gemini"
	"github.com/godeps/gopi/internal/llm/openai"
	"github.com/godeps/gopi/internal/llm/openai/responses"
	"github.com/godeps/gopi/internal/util"
)

// Client talks to the configured LLM endpoint: OpenAI chat-completions by
// default, or Anthropic / Gemini / OpenAI Responses when cfg.API is set.
type Client struct {
	httpClient *http.Client
	cfg        core.ModelConfig
	hooks      Hooks
	tools      []core.ToolDefinition
	system     string
}

// NewClient builds a streaming chat client.
func NewClient(cfg core.ModelConfig, hooks Hooks, tools []core.ToolDefinition, systemPrompt string) *Client {
	return NewClientWithHTTPClient(cfg, hooks, tools, systemPrompt, nil)
}

// NewClientWithHTTPClient allows a service to enforce its transport policy.
func NewClientWithHTTPClient(cfg core.ModelConfig, hooks Hooks, tools []core.ToolDefinition, systemPrompt string, hc *http.Client) *Client {
	if hc == nil {
		hc = util.DefaultHTTPClient()
	}
	return &Client{
		httpClient: hc,
		cfg:        cfg,
		hooks:      hooks,
		tools:      tools,
		system:     systemPrompt,
	}
}

// Stream runs a streaming chat completion over messages (+ optional system prompt / tools).
// All providers validate overrides before network I/O.
func (c *Client) Stream(ctx context.Context, messages []core.Message) iter.Seq2[core.StreamEvent, error] {
	switch c.cfg.API {
	case core.Anthropic:
		cfg := c.cfg
		if r, ok := c.hooks.Anthropic.(ThinkingResolver); ok {
			cfg.Think = r.EffectiveThinking(cfg)
		}
		req := anthropic.BuildRequest(cfg, c.system, messages, c.tools)
		if err := applyHook(ctx, c.hooks.Anthropic, &req, c.cfg); err != nil {
			return errorSeq(err)
		}
		return anthropic.Stream(ctx, c.httpClient, c.cfg, &req)
	case core.Gemini:
		req := gemini.BuildRequest(c.system, messages, c.tools)
		if err := c.applyGeminiThinking(ctx, &req); err != nil {
			return errorSeq(err)
		}
		return gemini.Stream(ctx, c.httpClient, c.cfg, &req)
	case core.OpenAIResponses:
		req := responses.BuildRequest(c.cfg, c.system, messages, c.tools)
		if err := applyHook(ctx, c.hooks.OpenAIResponses, req, c.cfg); err != nil {
			return errorSeq(err)
		}
		return responses.Stream(ctx, c.httpClient, c.cfg, req)
	default: // core.OpenAI or empty — both route to OpenAI-compatible chat completions
		req := openai.BuildRequest(c.cfg, c.system, messages, c.tools)
		if err := applyHook(ctx, c.hooks.OpenAI, req, c.cfg); err != nil {
			return errorSeq(err)
		}
		return openai.StreamChatCompletion(ctx, c.httpClient, c.cfg, req)
	}
}

// Compact sends a single non-streaming chat request and returns the
// assistant text. It satisfies llm.Compactor for session compaction.
func (c *Client) Compact(ctx context.Context, req llm.CompactRequest) (llm.CompactResult, error) {
	switch c.cfg.API {
	case core.Anthropic:
		antReq := anthropic.NewCompactRequest(c.cfg.Name, req.Prompt, req.MaxTokens)
		if err := applyHook(ctx, c.hooks.Anthropic, antReq, c.cfg); err != nil {
			return llm.CompactResult{}, err
		}
		return anthropic.CompactRequest(ctx, c.httpClient, c.cfg, antReq)
	case core.Gemini:
		greReq := gemini.BuildRequest("", []core.Message{{Role: core.RoleUser, Content: req.Prompt}}, nil)
		greReq.SetMaxOutputTokens(req.MaxTokens)
		if err := c.applyGeminiThinking(ctx, &greReq); err != nil {
			return llm.CompactResult{}, err
		}
		return gemini.CompactRequest(ctx, c.httpClient, c.cfg, &greReq)
	case core.OpenAIResponses:
		respReq := responses.NewCompactRequest(c.cfg, req.Prompt, req.MaxTokens)
		if err := applyHook(ctx, c.hooks.OpenAIResponses, respReq, c.cfg); err != nil {
			return llm.CompactResult{}, err
		}
		return responses.CompactRequest(ctx, c.httpClient, c.cfg, respReq)
	default:
		oaiReq := openai.NewCompactRequest(c.cfg, req.Prompt, req.MaxTokens)
		if err := applyHook(ctx, c.hooks.OpenAI, oaiReq, c.cfg); err != nil {
			return llm.CompactResult{}, err
		}
		return openai.CompactRequest(ctx, c.httpClient, c.cfg, oaiReq)
	}
}

// applyGeminiThinking runs the Gemini hook. Without a preset hook, budget
// style is the safe default for unknown models.
func (c *Client) applyGeminiThinking(ctx context.Context, req *gemini.GeminiRequest) error {
	if c.hooks.Gemini != nil {
		return applyHook(ctx, c.hooks.Gemini, req, c.cfg)
	}
	req.ApplyBudgetThinking(c.cfg.Think)
	return nil
}

func errorSeq(err error) iter.Seq2[core.StreamEvent, error] {
	return func(yield func(core.StreamEvent, error) bool) {
		yield(core.StreamEvent{}, err)
	}
}

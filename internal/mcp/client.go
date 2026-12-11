package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

const (
	protocolVersion = "2024-11-05"
)

// ToolDefinition is a subset of an MCP tools/list entry.
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
}

// Client is one MCP server session (any transport).
type Client interface {
	Initialize(ctx context.Context) error
	ListTools(ctx context.Context) ([]ToolDefinition, error)
	FindTool(ctx context.Context, name string) (*ToolDefinition, error)
	CallTool(ctx context.Context, name string, args map[string]any) (string, error)
	Close() error
}

// RawClient exposes structured results without flattening server errors or
// attachments into a string. The caller owns tool authorization.
type RawClient interface {
	Client
	CallRaw(context.Context, string, map[string]any) (json.RawMessage, error)
}

func NewHTTPClient(name string, cfg ServerConfig, hc *http.Client) (RawClient, error) {
	tr, err := newHTTPTransport(name, cfg)
	if err != nil {
		return nil, err
	}
	if hc != nil {
		copy := *hc
		copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		tr.client = &copy
		tr.sharedTransport = true
	}
	return newSession(name, tr), nil
}

// NewClient builds a Client for cfg. Supported transports: stdio (default), http.
func NewClient(name string, cfg ServerConfig) (Client, error) {
	switch {
	case cfg.IsStdio():
		tr, err := newStdioTransport(name, cfg)
		if err != nil {
			return nil, err
		}
		return newSession(name, tr), nil
	case cfg.IsHTTP():
		tr, err := newHTTPTransport(name, cfg)
		if err != nil {
			return nil, err
		}
		return newSession(name, tr), nil
	default:
		t := strings.TrimSpace(cfg.Transport)
		if t == "" {
			t = "(empty)"
		}
		return nil, fmt.Errorf("server %q: unsupported transport %q (stdio or http)", name, t)
	}
}

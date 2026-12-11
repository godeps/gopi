// Package mcp provides explicitly configured HTTP MCP discovery and structured
// tool calls. The host authorizes every invocation and owns the transport's
// network policy. No global config, process launch or credential discovery.
package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	upstream "github.com/godeps/gopi/internal/mcp"
)

type Tool = upstream.ToolDefinition
type Authorizer func(context.Context, string, json.RawMessage) (bool, error)
type Config struct {
	Name       string
	URL        string
	Headers    map[string]string
	HTTPClient *http.Client
	Authorize  Authorizer
}
type Client struct {
	conn      upstream.RawClient
	authorize Authorizer
}

func NewHTTP(cfg Config) (*Client, error) {
	u, err := url.Parse(cfg.URL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" || strings.TrimSpace(cfg.Name) == "" || cfg.HTTPClient == nil || cfg.Authorize == nil {
		return nil, errors.New("explicit MCP endpoint, HTTP client and authorization required")
	}
	conn, err := upstream.NewHTTPClient(cfg.Name, upstream.ServerConfig{Transport: "http", URL: cfg.URL, Headers: maps.Clone(cfg.Headers)}, cfg.HTTPClient)
	if err != nil {
		return nil, err
	}
	return &Client{conn: conn, authorize: cfg.Authorize}, nil
}
func (c *Client) Initialize(ctx context.Context) error          { return c.conn.Initialize(ctx) }
func (c *Client) ListTools(ctx context.Context) ([]Tool, error) { return c.conn.ListTools(ctx) }
func (c *Client) Inspect(ctx context.Context, name string) (*Tool, error) {
	return c.conn.FindTool(ctx, name)
}
func (c *Client) Close() error { return c.conn.Close() }
func (c *Client) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var object map[string]any
	dec := json.NewDecoder(strings.NewReader(string(args)))
	dec.UseNumber()
	if strings.TrimSpace(name) == "" || !json.Valid(args) || dec.Decode(&object) != nil || object == nil {
		return nil, errors.New("MCP tool and object arguments required")
	}
	allowed, err := c.authorize(ctx, name, append(json.RawMessage(nil), args...))
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, errors.New("MCP tool not authorized")
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	return c.conn.CallRaw(ctx, name, object)
}

// StdioConfig uses a host-owned stream connector. The SDK does not spawn an
// arbitrary executable, inherit ambient environment credentials, or install
// a sandbox. The connector must honor context and Close must unblock I/O.
type StdioConfig struct {
	Name      string
	Connect   func(context.Context) (io.ReadWriteCloser, error)
	Timeout   time.Duration
	Authorize Authorizer
}

func NewStdio(cfg StdioConfig) (*Client, error) {
	if strings.TrimSpace(cfg.Name) == "" || cfg.Connect == nil || cfg.Authorize == nil {
		return nil, errors.New("explicit MCP stream and authorization required")
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 60 * time.Second
	}
	c, err := upstream.NewStreamClient(cfg.Name, cfg.Connect, cfg.Timeout)
	if err != nil {
		return nil, err
	}
	return &Client{conn: c, authorize: cfg.Authorize}, nil
}

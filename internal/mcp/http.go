package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/godeps/gopi/internal/util"
)

const (
	httpNotifyTimeout = 5 * time.Second
	httpMaxBody       = 8 << 20 // 8 MiB
	headerSessionID   = "Mcp-Session-Id"
)

// httpTransport speaks JSON-RPC over HTTP POST (plain JSON or SSE body).
type httpTransport struct {
	name            string
	url             string
	headers         map[string]string
	client          *http.Client
	id              atomic.Int64
	sessionID       string
	sharedTransport bool
}

func newHTTPTransport(name string, cfg ServerConfig) (*httpTransport, error) {
	url := strings.TrimSpace(cfg.URL)
	if url == "" {
		return nil, fmt.Errorf("server %q: http transport requires url", name)
	}
	headers := make(map[string]string, len(cfg.Headers))
	maps.Copy(headers, cfg.Headers)
	return &httpTransport{
		name:    name,
		url:     url,
		headers: headers,
		client: &http.Client{
			Timeout:       defaultTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
			Transport: &http.Transport{
				Proxy: nil, // prefer direct; MCP endpoints are often local
				DialContext: (&net.Dialer{
					Timeout:   30 * time.Second,
					KeepAlive: 30 * time.Second,
				}).DialContext,
			},
		},
	}, nil
}

func (t *httpTransport) call(ctx context.Context, method string, params map[string]any) (json.RawMessage, error) {
	id := nextID(&t.id)
	payload, err := marshalRequest(id, method, params)
	if err != nil {
		return nil, err
	}
	req, err := t.newRequest(ctx, payload)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json, text/event-stream")

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mcp http %s: %w", method, err)
	}
	defer resp.Body.Close()

	if sid := resp.Header.Get(headerSessionID); sid != "" {
		t.sessionID = sid
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, httpMaxBody+1))
	if err != nil {
		return nil, fmt.Errorf("mcp http %s read: %w", method, err)
	}
	if len(body) > httpMaxBody {
		return nil, fmt.Errorf("mcp http %s: response too large", method)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf(
			"mcp http %s: HTTP %d: %s",
			method,
			resp.StatusCode,
			util.TruncateBytes(string(body), 300, "…"),
		)
	}

	rpc, err := parseHTTPOrSSEBody(body)
	if err != nil {
		return nil, err
	}
	// A different request's result must never settle the current tool call.
	if v, ok := rpc.ID.(float64); !ok || v != float64(id) || rpc.Method != "" {
		return nil, errResponseIDMismatch
	}
	if rpc.Error == nil && len(rpc.Result) == 0 {
		return nil, fmt.Errorf("mcp %s: missing result", method)
	}
	return resultOrError(method, rpc)
}

func (t *httpTransport) notify(ctx context.Context, method string, params map[string]any) error {
	payload, err := marshalNotification(method, params)
	if err != nil {
		return err
	}
	nctx, cancel := context.WithTimeout(ctx, httpNotifyTimeout)
	defer cancel()
	req, err := t.newRequest(nctx, payload)
	if err != nil {
		return err
	}
	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, httpMaxBody))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("mcp notify %s: HTTP %d", method, resp.StatusCode)
	}
	return nil
}

func (t *httpTransport) close() error {
	t.sessionID = ""
	if t.client != nil && !t.sharedTransport {
		t.client.CloseIdleConnections()
	}
	return nil
}

func (t *httpTransport) newRequest(ctx context.Context, payload []byte) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	if t.sessionID != "" {
		req.Header.Set(headerSessionID, t.sessionID)
	}
	return req, nil
}

// Package extension supplies host-controlled Go middleware and the PXB tool
// extension carrier. No discovery, installation, or process launch is implicit.
package extension

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"sort"
	"strings"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/ext/go/pxb"
	"github.com/godeps/gopi/internal/extension/transport/stdio"
)

type Authorize func(context.Context, durable.ToolRef, gopi.ToolIntent) (bool, error)
type Observer func(context.Context, durable.ToolRef, gopi.ToolIntent, gopi.ToolResult, error)
type Hooks struct {
	Before Authorize
	After  Observer
}

// Wrap adds a deny-only gate and an observer around a host executor. It never
// rewrites the immutable tool arguments, changes receipts or suppresses errors.
func Wrap(next durable.Executor, h Hooks) (durable.Executor, error) {
	if next == nil || h.Before == nil {
		return nil, errors.New("explicit executor and gate required")
	}
	return func(ctx context.Context, ref durable.ToolRef, in gopi.ToolIntent) (res gopi.ToolResult, err error) {
		clone := func() gopi.ToolIntent {
			return gopi.ToolIntent{Name: in.Name, Args: append(json.RawMessage(nil), in.Args...)}
		}
		defer func() {
			if h.After != nil {
				h.After(ctx, ref, clone(), res, err)
			}
		}()
		allowed, err := h.Before(ctx, ref, clone())
		if err != nil {
			return res, err
		}
		if !allowed {
			return gopi.ToolResult{Failed: true}, nil
		}
		return next(ctx, ref, clone())
	}, nil
}

type PXBConfig struct {
	Name, SessionID string
	Stream          io.ReadWriteCloser
	Authorize       Authorize
	// Notifications is an optional caller-owned buffered UI channel.
	// Saturated messages are dropped; it must not be closed while attached.
	Notifications chan<- pxb.NotifyMsg
}
type PXB struct {
	peer      *stdio.Transport
	authorize Authorize
	tools     map[string]gopi.Tool
}

// AttachPXB transfers ownership of an explicitly provisioned connection.
// Only registered tool calls are exposed. All peer-initiated host requests
// are denied. The host owns transport isolation and the authorization gate.
func AttachPXB(ctx context.Context, c PXBConfig) (*PXB, error) {
	if strings.TrimSpace(c.Name) == "" || c.Stream == nil || c.Authorize == nil {
		return nil, errors.New("explicit PXB connection and authorization required")
	}
	peer, err := stdio.AttachWithNotifications(ctx, c.Name, c.SessionID, c.Stream, c.Notifications)
	if err != nil {
		return nil, err
	}
	x := &PXB{peer: peer, authorize: c.Authorize, tools: map[string]gopi.Tool{}}
	for _, d := range peer.Tools() {
		var schema map[string]any
		if d.Name == "" || json.Unmarshal(d.SchemaJSON, &schema) != nil || schema == nil {
			peer.Close()
			return nil, errors.New("invalid PXB tool registration")
		}
		if _, exists := x.tools[d.Name]; exists {
			peer.Close()
			return nil, errors.New("duplicate PXB tool registration")
		}
		x.tools[d.Name] = gopi.Tool{Name: d.Name, Description: d.Description, InputSchema: append(json.RawMessage(nil), d.SchemaJSON...)}
	}
	return x, nil
}
func (x *PXB) Tools() []gopi.Tool {
	if x.peer.Closed() {
		return nil
	}
	out := make([]gopi.Tool, 0, len(x.tools))
	for _, d := range x.tools {
		d.InputSchema = append(json.RawMessage(nil), d.InputSchema...)
		out = append(out, d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func (x *PXB) Execute(ctx context.Context, ref durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
	var args map[string]any
	if _, ok := x.tools[in.Name]; !ok || json.Unmarshal(in.Args, &args) != nil || args == nil {
		return gopi.ToolResult{Failed: true}, nil
	}
	allow, err := x.authorize(ctx, ref, gopi.ToolIntent{Name: in.Name, Args: append(json.RawMessage(nil), in.Args...)})
	if err != nil {
		return gopi.ToolResult{}, err
	}
	if !allow {
		return gopi.ToolResult{Failed: true}, nil
	}
	res, err := x.peer.CallToolReceipt(ctx, in.Name, in.Args)
	if err != nil {
		return gopi.ToolResult{}, err
	}
	return gopi.ToolResult{Content: res.Content, Failed: res.IsError}, nil
}
func (x *PXB) Close() error { return x.peer.Close() }

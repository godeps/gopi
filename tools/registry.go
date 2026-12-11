// Package tools provides an explicitly authorized registry for the durable
// executor. No shell, filesystem, connector or tool is registered by default.
package tools

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
)

type Registration struct {
	Definition gopi.Tool
	// Validate must enforce the tool's complete schema and argument constraints.
	// The registry cannot infer business authorization from a JSON Schema.
	Validate func(json.RawMessage) error
	Invoke   durable.Executor
}
type Authorizer func(context.Context, durable.ToolRef, gopi.ToolIntent) (bool, error)
type Registry struct {
	entries   map[string]Registration
	authorize Authorizer
}

func New(entries []Registration, authorize Authorizer) (*Registry, error) {
	if authorize == nil {
		return nil, errors.New("tool authorization required")
	}
	r := &Registry{entries: map[string]Registration{}, authorize: authorize}
	for _, e := range entries {
		t := e.Definition
		var obj map[string]json.RawMessage
		if strings.TrimSpace(t.Name) == "" || e.Validate == nil || e.Invoke == nil || json.Unmarshal(t.InputSchema, &obj) != nil || obj == nil {
			return nil, errors.New("tool definition, validator and executor required")
		}
		if _, ok := r.entries[t.Name]; ok {
			return nil, errors.New("duplicate tool")
		}
		e.Definition.InputSchema = append(json.RawMessage(nil), t.InputSchema...)
		r.entries[t.Name] = e
	}
	return r, nil
}

// Catalog returns the caller-configured roster. The host must only register
// schemas the current principal is allowed to see. Call authorization is
// checked separately just before execution.
func (r *Registry) Catalog() []gopi.Tool {
	out := make([]gopi.Tool, 0, len(r.entries))
	for _, e := range r.entries {
		t := e.Definition
		t.InputSchema = append(json.RawMessage(nil), t.InputSchema...)
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func (r *Registry) Execute(ctx context.Context, ref durable.ToolRef, intent gopi.ToolIntent) (gopi.ToolResult, error) {
	if err := ctx.Err(); err != nil {
		return gopi.ToolResult{}, err
	}
	e, ok := r.entries[intent.Name]
	denied := gopi.ToolResult{Failed: true}
	if !ok {
		return denied, nil
	}
	var obj map[string]json.RawMessage
	if json.Unmarshal(intent.Args, &obj) != nil || obj == nil {
		return denied, nil
	}
	if err := e.Validate(append(json.RawMessage(nil), intent.Args...)); err != nil {
		return denied, nil
	}
	allowed, err := r.authorize(ctx, ref, gopi.ToolIntent{Name: intent.Name, Args: append(json.RawMessage(nil), intent.Args...)})
	if err != nil {
		return gopi.ToolResult{}, err
	}
	if !allowed {
		return denied, nil
	}
	if err = ctx.Err(); err != nil {
		return gopi.ToolResult{}, err
	}
	return e.Invoke(ctx, ref, intent)
}

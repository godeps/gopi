// Package codemode executes bounded declarative tool composition. It does
// not evaluate arbitrary Go/JS, spawn a shell, or grant tools or I/O.
// The host checkpoint/executor remains the sole effect authority.
package codemode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/godeps/gopi"
)

const MaxSteps = 64
const MaxBytes = 1 << 20

type Step struct {
	Tool string
	Args json.RawMessage
}
type Plan struct{ Steps []Step }
type Result struct{ Receipts []gopi.ToolResult }

// A reference object {"$receipt":0,"$pointer":"/field"} reads a JSON
// value from a previous tool's receipt. With no pointer, use its text.
func resolve(v any, receipts []gopi.ToolResult, index int) (any, error) {
	switch x := v.(type) {
	case map[string]any:
		if n, ok := x["$receipt"]; ok {
			if len(x) > 2 {
				return nil, errors.New("invalid receipt reference")
			}
			for k := range x {
				if k != "$receipt" && k != "$pointer" {
					return nil, errors.New("invalid reference key")
				}
			}
			num, ok := n.(json.Number)
			if !ok {
				return nil, errors.New("invalid receipt index")
			}
			i, e := strconv.Atoi(num.String())
			if e != nil || i < 0 || i >= index || i >= len(receipts) {
				return nil, errors.New("reference must point to prior receipt")
			}
			content := receipts[i].Content
			p, ok := x["$pointer"]
			if !ok {
				return content, nil
			}
			pointer, ok := p.(string)
			if !ok || (pointer != "" && !strings.HasPrefix(pointer, "/")) {
				return nil, errors.New("invalid JSON pointer")
			}
			value, e := decode([]byte(content))
			if e != nil {
				return nil, e
			}
			if pointer == "" {
				return value, nil
			}
			for _, part := range strings.Split(pointer[1:], "/") {
				if strings.Contains(strings.ReplaceAll(strings.ReplaceAll(part, "~0", ""), "~1", ""), "~") {
					return nil, errors.New("invalid pointer escape")
				}
				part = strings.ReplaceAll(strings.ReplaceAll(part, "~1", "/"), "~0", "~")
				switch node := value.(type) {
				case map[string]any:
					var exists bool
					value, exists = node[part]
					if !exists {
						return nil, errors.New("pointer not found")
					}
				case []any:
					j, e := strconv.Atoi(part)
					if e != nil || j < 0 || j >= len(node) {
						return nil, errors.New("pointer not found")
					}
					value = node[j]
				default:
					return nil, errors.New("pointer not found")
				}
			}
			return value, nil
		}
		out := map[string]any{}
		for k, value := range x {
			v, e := resolve(value, receipts, index)
			if e != nil {
				return nil, e
			}
			out[k] = v
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, value := range x {
			v, e := resolve(value, receipts, index)
			if e != nil {
				return nil, e
			}
			out[i] = v
		}
		return out, nil
	default:
		return v, nil
	}
}
func decode(raw []byte) (any, error) {
	if len(raw) > MaxBytes || !json.Valid(raw) {
		return nil, errors.New("invalid or oversized JSON")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var v any
	err := d.Decode(&v)
	return v, err
}

// Compile deterministically prepares a synthetic checkpoint. No provider
// request is made; it can also be used by a host model reconciler after a
// crash before this local checkpoint commits.
func Compile(plan Plan, i int, prior []gopi.ToolResult) (json.RawMessage, gopi.ModelStep, error) {
	var m gopi.ModelStep
	if i < 0 || i >= len(plan.Steps) || len(prior) != i {
		return nil, m, errors.New("invalid plan position")
	}
	step := plan.Steps[i]
	v, e := decode(step.Args)
	if e != nil {
		return nil, m, e
	}
	v, e = resolve(v, prior, i)
	if e != nil {
		return nil, m, e
	}
	if _, ok := v.(map[string]any); !ok {
		return nil, m, errors.New("tool args must be an object")
	}
	args, e := json.Marshal(v)
	if e != nil || len(args) > MaxBytes {
		return nil, m, errors.New("resolved args exceed budget")
	}
	raw, e := json.Marshal(struct {
		Plan  Plan
		Index int
		Args  json.RawMessage
	}{plan, i, args})
	if e != nil {
		return nil, m, e
	}
	h := sha256.Sum256(raw)
	id := "code-" + hex.EncodeToString(h[:])
	response, e := json.Marshal(gopi.Message{Role: gopi.RoleAssistant, ToolCalls: []gopi.ToolCall{{ID: id, Function: gopi.Function{Name: step.Tool, Arguments: string(args)}}}})
	if e != nil {
		return nil, m, e
	}
	m = gopi.ModelStep{Response: response, Tools: []gopi.ToolIntent{{Name: step.Tool, Args: args}}}
	return raw, m, m.Validate()
}

// Run validates the whole static plan against the explicit roster before
// any dispatch. Each step is checkpointed and uses the ordinary Tool path;
// failed or uncertain operations stop rather than continuing the program.
func Run(ctx context.Context, plan Plan, allowed []string, cp gopi.Checkpoints) (Result, error) {
	var result Result
	raw, e := json.Marshal(plan)
	if e != nil || len(raw) > MaxBytes || len(plan.Steps) < 1 || len(plan.Steps) > MaxSteps || cp == nil {
		return result, errors.New("invalid or oversized plan")
	}
	roster := map[string]bool{}
	for _, name := range allowed {
		roster[name] = true
	}
	for _, step := range plan.Steps {
		if !roster[step.Tool] || step.Tool == "" {
			return result, fmt.Errorf("tool is not in explicit roster: %q", step.Tool)
		}
		if v, e := decode(step.Args); e != nil {
			return result, e
		} else if _, ok := v.(map[string]any); !ok {
			return result, errors.New("tool args must be an object")
		}
	}
	for i := range plan.Steps {
		request, expected, e := Compile(plan, i, result.Receipts)
		if e != nil {
			return result, e
		}
		saved, e := cp.Model(ctx, i, request, func(context.Context) (gopi.ModelStep, error) { return expected, nil })
		if e != nil {
			return result, e
		}
		if e = saved.Validate(); e != nil {
			return result, e
		}
		a, _ := json.Marshal(saved)
		b, _ := json.Marshal(expected)
		if !bytes.Equal(a, b) {
			return result, errors.New("plan checkpoint changed")
		}
		receipt, e := cp.Tool(ctx, i, 0)
		if e != nil {
			return result, e
		}
		result.Receipts = append(result.Receipts, receipt)
		if receipt.Failed {
			return result, errors.New("plan tool failed")
		}
		if len(receipt.Content) > MaxBytes {
			return result, errors.New("receipt exceeds budget")
		}
	}
	return result, nil
}

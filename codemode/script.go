package codemode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/godeps/gopi"
)

// Sandbox is a host-owned isolated interpreter. It may only invoke the
// supplied tool callback; the caller owns its memory, CPU, process isolation
// and lifetime. RunScript does not execute JavaScript in the Go process.
type Sandbox interface {
	Execute(context.Context, string, []string, func(context.Context, string, json.RawMessage) (gopi.ToolResult, error)) (json.RawMessage, error)
}
type ScriptSpec struct {
	Source, EngineVersion string
	Allowed               []string
	Timeout               time.Duration
	MaxCalls              int
}
type scriptStep struct {
	Kind, Identity string
	Index          int
	Tool           string
	Args           json.RawMessage
	Final          json.RawMessage
}

func scriptIdentity(spec ScriptSpec, roster []string) string {
	b, _ := json.Marshal(struct {
		Source, Engine string
		Allowed        []string
		MaxCalls       int
	}{spec.Source, spec.EngineVersion, roster, spec.MaxCalls})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func scriptModel(step scriptStep) (gopi.ModelStep, error) {
	var msg gopi.Message
	msg.Role = gopi.RoleAssistant
	if step.Kind != "gopi.script.v1" || len(step.Identity) != 64 || step.Index < 0 || step.Index > MaxSteps {
		return gopi.ModelStep{}, errors.New("invalid script checkpoint")
	}
	if step.Tool != "" {
		if len(step.Final) != 0 {
			return gopi.ModelStep{}, errors.New("invalid script checkpoint")
		}
		v, e := decode(step.Args)
		if e != nil {
			return gopi.ModelStep{}, e
		}
		if _, ok := v.(map[string]any); !ok {
			return gopi.ModelStep{}, errors.New("object arguments required")
		}
		msg.ToolCalls = []gopi.ToolCall{{ID: fmt.Sprintf("script-%s-%d", step.Identity, step.Index), Function: gopi.Function{Name: step.Tool, Arguments: string(step.Args)}}}
	} else {
		if len(step.Args) != 0 || len(step.Final) > MaxBytes || !json.Valid(step.Final) {
			return gopi.ModelStep{}, errors.New("invalid final script output")
		}
		msg.Content = string(step.Final)
	}
	raw, e := json.Marshal(msg)
	if e != nil {
		return gopi.ModelStep{}, e
	}
	result := gopi.ModelStep{Response: raw}
	if step.Tool != "" {
		result.Tools = []gopi.ToolIntent{{Name: step.Tool, Args: step.Args}}
	}
	return result, result.Validate()
}

// ScriptReconciler regenerates a purely local synthetic model checkpoint.
// Install it ONLY for a dedicated script run, never a real provider run.
// expectedIdentity must be derived from the admitted immutable ScriptSpec.
func ScriptReconciler(spec ScriptSpec) func(context.Context, string, int, json.RawMessage) (gopi.ModelStep, bool, error) {
	roster := append([]string(nil), spec.Allowed...)
	sort.Strings(roster)
	id := scriptIdentity(spec, roster)
	return func(_ context.Context, _ string, index int, raw json.RawMessage) (gopi.ModelStep, bool, error) {
		var step scriptStep
		if json.Unmarshal(raw, &step) != nil || step.Identity != id || step.Index != index {
			return gopi.ModelStep{}, false, nil
		}
		if step.Tool != "" {
			found := false
			for _, name := range roster {
				if name == step.Tool {
					found = true
					break
				}
			}
			if !found || index >= spec.MaxCalls {
				return gopi.ModelStep{}, false, nil
			}
		}
		m, e := scriptModel(step)
		return m, e == nil, e
	}
}

// RunScript re-executes a script from its beginning on recovery. Each
// tool call is bound to its ordinal, source, roster and arguments before
// dispatch. Completed calls replay their receipts; a divergent trace fails
// closed. The final script output also becomes an immutable checkpoint.
// The sandbox must serialize tool calls; nondeterministic scripts are not
// promised to resume at arbitrary VM instruction positions.
func RunScript(ctx context.Context, spec ScriptSpec, sandbox Sandbox, cp gopi.Checkpoints) (json.RawMessage, error) {
	if sandbox == nil || cp == nil || spec.Source == "" || len(spec.Source) > MaxBytes || spec.EngineVersion == "" || spec.MaxCalls < 1 || spec.MaxCalls > MaxSteps || spec.Timeout <= 0 || spec.Timeout > 10*time.Minute {
		return nil, errors.New("invalid script execution specification")
	}
	roster := append([]string(nil), spec.Allowed...)
	sort.Strings(roster)
	permitted := map[string]bool{}
	for _, name := range roster {
		if name == "" || permitted[name] {
			return nil, errors.New("invalid script tool roster")
		}
		permitted[name] = true
	}
	identity := scriptIdentity(spec, roster)
	ctx, cancel := context.WithTimeout(ctx, spec.Timeout)
	defer cancel()
	index := 0
	var mu sync.Mutex
	var sticky error
	closed := false
	checkpoint := func(step scriptStep) (gopi.ModelStep, error) {
		raw, e := json.Marshal(step)
		if e != nil {
			return gopi.ModelStep{}, e
		}
		expected, e := scriptModel(step)
		if e != nil {
			return gopi.ModelStep{}, e
		}
		saved, e := cp.Model(ctx, step.Index, raw, func(context.Context) (gopi.ModelStep, error) { return expected, nil })
		if e != nil {
			return gopi.ModelStep{}, e
		}
		a, _ := json.Marshal(saved)
		b, _ := json.Marshal(expected)
		if !bytes.Equal(a, b) {
			return gopi.ModelStep{}, errors.New("script trace changed")
		}
		return saved, nil
	}
	tool := func(_ context.Context, name string, args json.RawMessage) (gopi.ToolResult, error) {
		mu.Lock()
		defer mu.Unlock()
		var result gopi.ToolResult
		if closed {
			return result, errors.New("script execution already closed")
		}
		if sticky != nil {
			return result, sticky
		}
		if e := ctx.Err(); e != nil {
			sticky = e
			return result, e
		}
		if !permitted[name] || index >= spec.MaxCalls {
			sticky = errors.New("script tool denied or budget exhausted")
			return result, sticky
		}
		step := scriptStep{Kind: "gopi.script.v1", Identity: identity, Index: index, Tool: name, Args: append(json.RawMessage(nil), args...)}
		if _, e := checkpoint(step); e != nil {
			sticky = e
			return result, e
		}
		result, e := cp.Tool(ctx, index, 0)
		if e != nil {
			sticky = e
			return result, e
		}
		index++
		if result.Failed || len(result.Content) > MaxBytes {
			sticky = errors.New("script tool failed or receipt too large")
			return result, sticky
		}
		return result, nil
	}
	output, e := sandbox.Execute(ctx, spec.Source, roster, tool)
	mu.Lock()
	defer mu.Unlock()
	closed = true
	if sticky != nil {
		return nil, sticky
	}
	if e != nil {
		return nil, e
	}
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	if len(output) > MaxBytes || !json.Valid(output) {
		return nil, errors.New("invalid script output")
	}
	step := scriptStep{Kind: "gopi.script.v1", Identity: identity, Index: index, Final: output}
	if _, e = checkpoint(step); e != nil {
		return nil, e
	}
	return append(json.RawMessage(nil), output...), nil
}

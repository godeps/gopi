package durable

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"

	"github.com/godeps/gopi"
)

const (
	SpawnChildTool  = "gopi_spawn_child"
	WaitChildTool   = "gopi_wait_child"
	ChildStatusTool = "gopi_child_status"
)

// DelegationPolicy is an explicit host capability, not an inherited grant.
// Both callbacks run outside the SQL transaction and must not have side
// effects. Resolve maps a model-proposed objective to a scoped child request.
// Allow authorizes each spawn, status and wait intent, including on resume.
type DelegationPolicy struct {
	Allow          func(context.Context, Lease, ToolRef, gopi.ToolIntent) (bool, error)
	Resolve        func(context.Context, Lease, ToolRef, gopi.ToolIntent) (ChildSpec, error)
	MaxChildren    int
	MaxResultBytes int
}

func isDelegation(name string) bool {
	return name == SpawnChildTool || name == WaitChildTool || name == ChildStatusTool
}

func DelegationTools() []gopi.Tool {
	return []gopi.Tool{
		{Name: SpawnChildTool, Description: "Start a scoped child agent to investigate an objective. Returns a stable child task ID.", InputSchema: json.RawMessage(`{"type":"object","properties":{"objective":{"type":"string"}},"required":["objective"],"additionalProperties":false}`)},
		{Name: WaitChildTool, Description: "Durably wait for a direct child agent and obtain its final result.", InputSchema: json.RawMessage(`{"type":"object","properties":{"child_id":{"type":"string"}},"required":["child_id"],"additionalProperties":false}`)},
		{Name: ChildStatusTool, Description: "Read a direct child agent's current state.", InputSchema: json.RawMessage(`{"type":"object","properties":{"child_id":{"type":"string"}},"required":["child_id"],"additionalProperties":false}`)},
	}
}

func delegationArg(raw json.RawMessage, key string) (string, bool) {
	var args map[string]json.RawMessage
	if json.Unmarshal(raw, &args) != nil || len(args) != 1 {
		return "", false
	}
	var value string
	if json.Unmarshal(args[key], &value) != nil || strings.TrimSpace(value) == "" || len(value) > 64<<10 {
		return "", false
	}
	return value, true
}

// delegation never claims an external I/O intent. Child admission and the
// spawn receipt are a single transaction. Waiting leaves the tool pending
// and changes the parent task state atomically. The new owner replays the
// original model response and completes the pending tool when the child ends.
func (r *Run) delegation(ctx context.Context, step, index int, in gopi.ToolIntent) (gopi.ToolResult, error) {
	ref := r.ref(step, index)
	p := r.opts.Delegation
	if r.lease == nil || p == nil || p.Allow == nil {
		return gopi.ToolResult{}, ErrChanged
	}
	key := "child_id"
	if in.Name == SpawnChildTool {
		key = "objective"
	}
	arg, valid := delegationArg(in.Args, key)
	allowed := false
	var spec ChildSpec
	var err error
	if valid {
		allowed, err = p.Allow(ctx, *r.lease, ref, gopi.ToolIntent{Name: in.Name, Args: append(json.RawMessage(nil), in.Args...)})
		if err != nil {
			return gopi.ToolResult{}, err
		}
	}
	if allowed && in.Name == SpawnChildTool {
		if p.Resolve == nil {
			allowed = false
		} else {
			spec, err = p.Resolve(ctx, *r.lease, ref, gopi.ToolIntent{Name: in.Name, Args: append(json.RawMessage(nil), in.Args...)})
			if err != nil {
				return gopi.ToolResult{}, err
			}
			if spec.Binding == "" || spec.Version == "" || !json.Valid(spec.Request) {
				return gopi.ToolResult{}, ErrChanged
			}
		}
	}
	var result gopi.ToolResult
	suspended := false
	err = r.transaction(ctx, func(tx *sql.Tx) error {
		var state, raw, saved, op, modelRaw, requestRaw string
		if e := tx.QueryRowContext(ctx, r.s.q("SELECT t.state,t.intent,t.result,t.operation_id,m.response,m.request FROM gopi_tools t JOIN gopi_model_steps m ON m.run_id=t.run_id AND m.step=t.step AND m.state='done' WHERE t.run_id=? AND t.step=? AND t.position=?"), r.id, step, index).Scan(&state, &raw, &saved, &op, &modelRaw, &requestRaw); e != nil {
			return e
		}
		var current gopi.ToolIntent
		var model gopi.ModelStep
		if op != ref.OperationID || json.Unmarshal([]byte(raw), &current) != nil || !sameJSON(in, current) || json.Unmarshal([]byte(modelRaw), &model) != nil || model.Validate() != nil || index >= len(model.Tools) || !sameJSON(in, model.Tools[index]) {
			return ErrChanged
		}
		if state == "done" {
			return json.Unmarshal([]byte(saved), &result)
		}
		if state != "pending" {
			return ErrUnknown
		}
		if e := r.checkCancellation(ctx, tx); e != nil {
			return e
		}
		var pending int
		if e := tx.QueryRowContext(ctx, r.s.q("SELECT count(*) FROM gopi_tools WHERE run_id=? AND (step<? OR (step=? AND position<?)) AND state<>'done'"), r.id, step, step, index).Scan(&pending); e != nil {
			return e
		}
		if pending != 0 {
			return ErrOrder
		}
		var request gopi.Request
		if json.Unmarshal([]byte(requestRaw), &request) != nil {
			return ErrChanged
		}
		offered := false
		for _, tool := range request.Tools {
			if tool.Name == in.Name {
				offered = true
				break
			}
		}
		if !allowed || !offered {
			result.Failed = true
		} else {
			switch in.Name {
			case SpawnChildTool:
				max := p.MaxChildren
				if max <= 0 {
					max = 8
				}
				if max > 1000 {
					max = 1000
				}
				var count int
				if e := tx.QueryRowContext(ctx, r.s.q("SELECT count(*) FROM gopi_tasks WHERE parent_id=?"), r.id).Scan(&count); e != nil {
					return e
				}
				if count >= max {
					result.Failed = true
					break
				}
				var child Task
				// Key is exclusively derived from this durable operation, not the model.
				if e := r.s.submitTask(ctx, tx, TaskSpec{ID: ChildTaskID(r.id, ref.OperationID), ParentID: r.id, Binding: spec.Binding, Version: spec.Version, Request: spec.Request}, &child); e != nil {
					return e
				}
				payload, _ := json.Marshal(map[string]string{"child_id": child.ID, "state": string(child.State)})
				result.Content = string(payload)
			case WaitChildTool, ChildStatusTool:
				child, e := scanTask(tx.QueryRowContext(ctx, r.s.q("SELECT "+taskFields+" FROM gopi_tasks WHERE id=? AND parent_id=?"), arg, r.id))
				if errors.Is(e, sql.ErrNoRows) {
					result.Failed = true
					break
				}
				if e != nil {
					return e
				}
				if in.Name == WaitChildTool && !child.State.Terminal() {
					if e = r.s.ensureSettled(ctx, tx, r.id, false); e != nil {
						return e
					}
					now, e := r.s.now(ctx, tx)
					if e != nil {
						return e
					}
					if _, e = tx.ExecContext(ctx, r.s.q("UPDATE gopi_tasks SET state='waiting',wait_name=?,worker='',lease_until=0,updated=? WHERE id=?"), childWaitPrefix+child.ID, now, r.id); e != nil {
						return e
					}
					if _, e = r.s.addTaskEvent(ctx, tx, r.id, "waiting_child_tool", Waiting, now); e != nil {
						return e
					}
					suspended = true
					return nil
				}
				payload := map[string]any{"child_id": child.ID, "state": string(child.State)}
				if in.Name == WaitChildTool && child.State == Succeeded {
					var answer gopi.Result
					if json.Unmarshal(child.Result, &answer) != nil || answer.Final == nil {
						result.Failed = true
						break
					}
					max := p.MaxResultBytes
					if max <= 0 {
						max = 32 << 10
					}
					if len(answer.Final.Content) > max {
						payload["result_omitted"] = true
					} else {
						payload["answer"] = answer.Final.Content
					}
				}
				encoded, e := json.Marshal(payload)
				if e != nil {
					return e
				}
				result.Content = string(encoded)
			default:
				return ErrChanged
			}
		}
		encoded, e := json.Marshal(result)
		if e != nil {
			return e
		}
		_, e = tx.ExecContext(ctx, r.s.q("UPDATE gopi_tools SET state='done',result=? WHERE run_id=? AND step=? AND position=? AND state='pending'"), string(encoded), r.id, step, index)
		return e
	})
	if err != nil {
		return gopi.ToolResult{}, err
	}
	if suspended {
		return gopi.ToolResult{}, gopi.ErrSuspended
	}
	return result, nil
}

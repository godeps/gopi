package extension

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
	"github.com/godeps/gopi/ext/go/pxb"
)

type InterceptAuthorizer func(context.Context, pxb.InterceptReq) (bool, error)

// Intercept returns an explicitly authorized extension proposal. The host
// decides what to admit before persistence. Rewrites are never silently
// applied to an already committed model request or effect receipt.
func (x *PXB) Intercept(ctx context.Context, request pxb.InterceptReq, allow InterceptAuthorizer) (pxb.InterceptResp, error) {
	if allow == nil {
		return pxb.InterceptResp{}, errors.New("intercept authorization required")
	}
	raw, e := json.Marshal(request)
	if e != nil || len(raw) > 1<<20 {
		return pxb.InterceptResp{}, errors.New("invalid intercept request")
	}
	var detached pxb.InterceptReq
	if e = json.Unmarshal(raw, &detached); e != nil {
		return pxb.InterceptResp{}, e
	}
	allowed, e := allow(ctx, detached)
	if e != nil {
		return pxb.InterceptResp{}, e
	}
	if !allowed {
		return pxb.InterceptResp{}, errors.New("extension intercept denied")
	}
	if e = ctx.Err(); e != nil {
		return pxb.InterceptResp{}, e
	}
	result, e := x.peer.Intercept(ctx, request)
	if e != nil {
		return pxb.InterceptResp{}, e
	}
	raw, e = json.Marshal(result)
	if e != nil || len(raw) > 1<<20 {
		return pxb.InterceptResp{}, errors.New("invalid intercept response")
	}
	return result, nil
}

// GateTools adds a deny-only extension gate to an existing authorized tool
// executor. A rewrite of immutable arguments is rejected before dispatch;
// the host can instead admit a new intent at an explicit planning boundary.
// Post-tool proposals must not replace or conceal the actual receipt.
func (x *PXB) GateTools(next durable.Executor, allow InterceptAuthorizer) (durable.Executor, error) {
	if next == nil || allow == nil {
		return nil, errors.New("explicit executor and intercept policy required")
	}
	return func(ctx context.Context, ref durable.ToolRef, in gopi.ToolIntent) (gopi.ToolResult, error) {
		proposed, e := x.Intercept(ctx, pxb.InterceptReq{Event: pxb.EvToolCall, ToolName: in.Name, ToolCallID: ref.OperationID, Input: append([]byte(nil), in.Args...)}, allow)
		if e != nil {
			return gopi.ToolResult{}, e
		}
		if proposed.Block || proposed.Cancel || proposed.Stop || len(proposed.Input) != 0 {
			return gopi.ToolResult{Failed: true}, nil
		}
		if e = ctx.Err(); e != nil {
			return gopi.ToolResult{}, e
		}
		return next(ctx, ref, in)
	}, nil
}

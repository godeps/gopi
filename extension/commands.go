package extension

import (
	"context"
	"encoding/json"
	"errors"
	"sort"

	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/ext/go/pxb"
)

func cloneRequest(in ai.Request) (ai.Request, error) {
	var out ai.Request
	raw, e := json.Marshal(in)
	if e != nil {
		return out, e
	}
	e = json.Unmarshal(raw, &out)
	return out, e
}

type CommandAuthorizer func(context.Context, string, string) (bool, error)

func (x *PXB) Commands() []pxb.RegisterCommand {
	if x.peer.Closed() {
		return nil
	}
	commands := x.peer.Commands()
	sort.Slice(commands, func(i, j int) bool { return commands[i].Name < commands[j].Name })
	return commands
}

// CallCommand returns the extension's proposed UI response. Submit is data;
// it never automatically creates an agent turn or executes another action.
func (x *PXB) CallCommand(ctx context.Context, name, args string, allow CommandAuthorizer) (pxb.CommandResponse, error) {
	if allow == nil || !x.peer.HasCommand(name) || len(args) > 64<<10 {
		return pxb.CommandResponse{}, errors.New("unavailable command or authorization")
	}
	ok, e := allow(ctx, name, args)
	if e != nil {
		return pxb.CommandResponse{}, e
	}
	if !ok {
		return pxb.CommandResponse{}, errors.New("extension command denied")
	}
	if e = ctx.Err(); e != nil {
		return pxb.CommandResponse{}, e
	}
	return x.peer.CallCommand(ctx, name, args)
}

type EventAuthorizer func(context.Context, pxb.EventNotify) (bool, error)

// Emit sends only explicitly authorized lifecycle data, and does not
// turn extension observations into execution authority.
func (x *PXB) Emit(ctx context.Context, ev pxb.EventNotify, allow EventAuthorizer) error {
	if allow == nil {
		return errors.New("event authorization required")
	}
	copy := ev
	copy.Input = append([]byte(nil), ev.Input...)
	ok, e := allow(ctx, copy)
	if e != nil {
		return e
	}
	if !ok {
		return errors.New("extension event denied")
	}
	return x.peer.EmitContext(ctx, ev)
}

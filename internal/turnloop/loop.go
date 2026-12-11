// Package turnloop owns model/tool round ordering for both the public
// checkpointed Runner and the inherited local TUI. Adapters own persistence,
// streaming projection, provider policy and authorized tool dispatch.
package turnloop

import (
	"context"
	"errors"

	"github.com/godeps/gopi/internal/core"
)

type Limits struct {
	Models, Tools int
	// SettleCancelledBatch permits a local adapter to append cancellation
	// stubs for committed intents; it must not start effects with a dead context.
	SettleCancelledBatch bool
}
type Driver struct {
	// Model returns stopped=true when the consumer stopped before an assistant
	// message was committed. It may prepare or compact context before dispatch.
	Model func(context.Context, int) (core.Message, bool, error)
	// Tools settles the entire committed batch, in intent order. A host may
	// explicitly stop at a settled boundary without requesting another model.
	Tools  func(context.Context, int, core.Message) (bool, error)
	Finish func(context.Context, int, core.Message) error
}

var ErrModelBudget = errors.New("model step budget exhausted")
var ErrToolBudget = errors.New("tool budget exhausted")

// Run owns the common control flow. A zero limit is unbounded; callers must
// select limits appropriate to their execution policy.
func Run(ctx context.Context, l Limits, d Driver) error {
	if d.Model == nil || d.Tools == nil || d.Finish == nil {
		return errors.New("incomplete turn driver")
	}
	used := 0
	for step := 0; l.Models <= 0 || step < l.Models; step++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		msg, stop, err := d.Model(ctx, step)
		if err != nil || stop {
			return err
		}
		if len(msg.ToolCalls) == 0 {
			return d.Finish(ctx, step, msg)
		}
		if l.Tools > 0 && len(msg.ToolCalls) > l.Tools-used {
			return ErrToolBudget
		}
		used += len(msg.ToolCalls)
		// The adapter is responsible for recording already-claimed effects;
		// never dispatch a new batch after cancellation.
		if err = ctx.Err(); err != nil && !l.SettleCancelledBatch {
			return err
		}
		stop, err = d.Tools(ctx, step, msg)
		if err != nil || stop {
			return err
		}
	}
	return ErrModelBudget
}

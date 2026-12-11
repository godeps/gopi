// Package task provides a caller-driven worker for GoPi's fenced SQL tasks.
// It does not start a daemon, create a network service or load credentials.
package task

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
)

// Factory must resolve the pinned model configuration and current authorized
// tools for the task. The task request is immutable; no automatic fallbacks.
type Factory func(context.Context, durable.Task) (*gopi.Runner, durable.Options, error)
type Config struct {
	Store             *durable.Store
	WorkerID, Version string
	LeaseTTL          time.Duration
	Factory           Factory
}
type Worker struct{ cfg Config }
type Outcome struct {
	TaskID string
	State  durable.TaskState
	Result gopi.Result
}

func New(cfg Config) (*Worker, error) {
	if cfg.Store == nil || cfg.Factory == nil || cfg.WorkerID == "" || cfg.Version == "" || cfg.LeaseTTL < 100*time.Millisecond || cfg.LeaseTTL > 24*time.Hour {
		return nil, errors.New("task worker requires store, identity, version, factory and valid lease TTL")
	}
	return &Worker{cfg: cfg}, nil
}

// SubmitAgent stores a versioned request. The binding must cover the model,
// account and tool authorization; never put credentials in the binding.
func SubmitAgent(ctx context.Context, s *durable.Store, spec durable.TaskSpec, req gopi.Request) (durable.Task, error) {
	raw, err := json.Marshal(req)
	if err != nil {
		return durable.Task{}, err
	}
	spec.Request = raw
	return s.SubmitTask(ctx, spec)
}

// RunOnce claims one eligible task and runs the shared Agent loop. Heartbeat
// failures cancel execution. An interrupted caller leaves its lease to expire;
// uncertain model/tool results enter Blocked and require explicit resumption.
// Terminal status and the result are committed atomically after checkpoints.
func (w *Worker) RunOnce(ctx context.Context) (out Outcome, err error) {
	t, lease, err := w.cfg.Store.ClaimTask(ctx, w.cfg.WorkerID, w.cfg.Version, w.cfg.LeaseTTL)
	if err != nil {
		return out, err
	}
	return w.runClaimed(ctx, t, lease)
}

// RunTask advances only one exact versioned task. SQL remains the sole lease
// and effect authority even when an external workflow schedules this method.
func (w *Worker) RunTask(ctx context.Context, id string) (Outcome, error) {
	t, l, err := w.cfg.Store.ClaimTaskID(ctx, id, w.cfg.WorkerID, w.cfg.Version, w.cfg.LeaseTTL)
	if err != nil {
		return Outcome{}, err
	}
	return w.runClaimed(ctx, t, l)
}
func (w *Worker) Version() string { return w.cfg.Version }
func (w *Worker) runClaimed(ctx context.Context, t durable.Task, lease durable.Lease) (out Outcome, err error) {
	s := w.cfg.Store
	out.TaskID = t.ID
	out.State = durable.Running
	runCtx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		tick := time.NewTicker(w.cfg.LeaseTTL / 3)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-runCtx.Done():
				return
			case <-tick.C:
				if e := s.RenewTask(runCtx, lease, w.cfg.LeaseTTL); e != nil {
					cancel(e)
					return
				}
			}
		}
	}()
	func() {
		defer func() { close(stop); <-stopped }()
		var req gopi.Request
		dec := json.NewDecoder(bytes.NewReader(t.Request))
		dec.DisallowUnknownFields()
		if e := dec.Decode(&req); e != nil {
			err = errors.New("invalid stored agent request")
			return
		}
		if e := dec.Decode(new(any)); e != io.EOF {
			err = errors.New("invalid stored agent request")
			return
		}
		runner, opts, e := w.cfg.Factory(runCtx, t)
		if e != nil {
			err = e
			return
		}
		if runner == nil {
			err = errors.New("task factory returned no runner")
			return
		}
		if opts.Binding != t.Binding || opts.ParentID != t.ParentID {
			err = durable.ErrChanged
			return
		}
		cp, e := s.OpenTaskRun(runCtx, lease, opts)
		if e != nil {
			err = e
			return
		}
		out.Result, err = runner.RunDetailed(runCtx, req, cp)
	}()
	if err == gopi.ErrSuspended {
		out.State = durable.Waiting
		return out, nil
	}
	if cause := context.Cause(runCtx); cause != nil {
		return out, errors.Join(err, cause)
	}
	if errors.Is(err, durable.ErrLeaseLost) {
		return out, err
	}
	if err == nil {
		if out.Result.Final == nil {
			return out, errors.New("agent completed without final result")
		}
		result, e := json.Marshal(out.Result)
		if e != nil {
			return out, e
		}
		if e = s.FinishTask(ctx, lease, durable.Succeeded, result); e == nil {
			out.State = durable.Succeeded
			return out, nil
		} else if errors.Is(e, durable.ErrCancellationRequested) {
			err = e
		} else {
			return out, e
		}
	}
	state := durable.Failed
	code := json.RawMessage(`{"code":"agent_failed"}`)
	if errors.Is(err, durable.ErrCancellationRequested) {
		state = durable.Cancelled
		code = json.RawMessage(`{"code":"cancel_requested"}`)
	}
	if errors.Is(err, durable.ErrUnknown) {
		state = durable.Blocked
		code = json.RawMessage(`{"code":"reconciliation_required"}`)
	}
	finish := s.FinishTask(ctx, lease, state, code)
	if errors.Is(finish, durable.ErrUnknown) && state != durable.Blocked {
		state = durable.Blocked
		finish = s.FinishTask(ctx, lease, state, json.RawMessage(`{"code":"reconciliation_required"}`))
	}
	if finish == nil {
		out.State = state
	}
	return out, errors.Join(err, finish)
}

// Package agent adds in-process lifecycle control to the shared GoPi loop.
// Its idle/running state is not a persistent task scheduler. Callers supply
// one checkpoint owner for each logical prompt and retain its run identity.
package agent

import (
	"context"
	"errors"
	"sync"

	"github.com/godeps/gopi"
)

var ErrBusy = errors.New("agent already running")
var ErrIdle = errors.New("agent is idle")
var ErrSteeringUnsupported = errors.New("checkpoint owner does not accept steering")

type SteeringSink interface {
	EnqueueSteering(context.Context, string, string) error
}
type Agent struct {
	mu     sync.Mutex
	runner *gopi.Runner
	active *turn
}
type turn struct {
	cancel context.CancelFunc
	done   chan struct{}
	cp     gopi.Checkpoints
}
type State struct{ Running bool }

func New(cfg gopi.Config) (*Agent, error) {
	r, err := gopi.New(cfg)
	if err != nil {
		return nil, err
	}
	return &Agent{runner: r}, nil
}
func (a *Agent) State() State {
	a.mu.Lock()
	defer a.mu.Unlock()
	return State{Running: a.active != nil}
}
func (a *Agent) Prompt(ctx context.Context, req gopi.Request, cp gopi.Checkpoints) (gopi.Result, error) {
	if cp == nil {
		return gopi.Result{}, errors.New("checkpoint owner required")
	}
	a.mu.Lock()
	if a.active != nil {
		a.mu.Unlock()
		return gopi.Result{}, ErrBusy
	}
	ctx, cancel := context.WithCancel(ctx)
	t := &turn{cancel: cancel, done: make(chan struct{}), cp: cp}
	a.active = t
	a.mu.Unlock()
	defer func() { cancel(); a.mu.Lock(); a.active = nil; close(t.done); a.mu.Unlock() }()
	return a.runner.RunDetailed(ctx, req, cp)
}

// Abort requests cancellation; it cannot undo committed or uncertain effects.
func (a *Agent) Abort() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.active == nil {
		return false
	}
	a.active.cancel()
	return true
}
func (a *Agent) WaitForIdle(ctx context.Context) error {
	a.mu.Lock()
	t := a.active
	a.mu.Unlock()
	if t == nil {
		return nil
	}
	select {
	case <-t.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Steer enqueues to the current logical run. The checkpoint owner determines
// the next safe step boundary. An accepted message may remain pending if the
// turn terminates before another boundary.
func (a *Agent) Steer(ctx context.Context, id, message string) error {
	a.mu.Lock()
	t := a.active
	a.mu.Unlock()
	if t == nil {
		return ErrIdle
	}
	sink, ok := t.cp.(SteeringSink)
	if !ok {
		return ErrSteeringUnsupported
	}
	return sink.EnqueueSteering(ctx, id, message)
}

// Package subagent exposes fenced host-controlled child-agent orchestration.
// Child requests must be explicitly scoped by the caller. Wait is a durable
// suspension primitive used at a settled task boundary, not a blocking tool.
package subagent

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/durable"
)

type Authorize func(context.Context, durable.Lease, Spec) (bool, error)
type Spec struct {
	Key, Binding, Version string
	Request               gopi.Request
}
type Controller struct {
	store     *durable.Store
	authorize Authorize
}

func New(s *durable.Store, a Authorize) (*Controller, error) {
	if s == nil || a == nil {
		return nil, errors.New("subagent store and authorizer required")
	}
	return &Controller{store: s, authorize: a}, nil
}
func (c *Controller) Spawn(ctx context.Context, parent durable.Lease, spec Spec) (durable.Task, error) {
	// Serialize before calling policy, so mutable callback arguments cannot
	// change the request admitted to the database.
	raw, err := json.Marshal(spec.Request)
	if err != nil {
		return durable.Task{}, err
	}
	var detached gopi.Request
	if err = json.Unmarshal(raw, &detached); err != nil {
		return durable.Task{}, err
	}
	checked := spec
	checked.Request = detached
	allowed, err := c.authorize(ctx, parent, checked)
	if err != nil {
		return durable.Task{}, err
	}
	if !allowed {
		return durable.Task{}, errors.New("subagent not authorized")
	}
	return c.store.SpawnChild(ctx, parent, durable.ChildSpec{Key: spec.Key, Binding: spec.Binding, Version: spec.Version, Request: raw})
}
func (c *Controller) Status(ctx context.Context, parentID, childID string) (durable.Task, error) {
	return c.store.Child(ctx, parentID, childID)
}
func (c *Controller) List(ctx context.Context, parentID string) ([]durable.Task, error) {
	return c.store.Children(ctx, parentID)
}
func (c *Controller) Wait(ctx context.Context, parent durable.Lease, childID string) (durable.Task, bool, error) {
	return c.store.WaitChild(ctx, parent, childID)
}

// Tools describes the explicitly opt-in model-facing delegation controls.
// Install durable.Options.Delegation on a fenced task before exposing them.
func Tools() []gopi.Tool { return durable.DelegationTools() }

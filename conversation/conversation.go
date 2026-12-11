// Package conversation is a thin host-controlled SDK for ordered, durable
// conversations. Its SQL transcript, inbox and task results share one
// transactional authority. It does not own user authentication or grants.
package conversation

import (
	"context"

	"github.com/godeps/gopi"
	"github.com/godeps/gopi/ai"
	"github.com/godeps/gopi/durable"
)

type Conversation struct {
	store *durable.Store
	id    string
}

func New(ctx context.Context, s *durable.Store, spec durable.ConversationSpec) (*Conversation, error) {
	if s == nil {
		return nil, durable.ErrChanged
	}
	if _, err := s.CreateConversation(ctx, spec); err != nil {
		return nil, err
	}
	return &Conversation{store: s, id: spec.ID}, nil
}
func Open(ctx context.Context, s *durable.Store, id string) (*Conversation, error) {
	if s == nil {
		return nil, durable.ErrChanged
	}
	if _, err := s.GetConversation(ctx, id); err != nil {
		return nil, err
	}
	return &Conversation{store: s, id: id}, nil
}
func (c *Conversation) ID() string { return c.id }
func (c *Conversation) State(ctx context.Context) (durable.Conversation, error) {
	return c.store.GetConversation(ctx, c.id)
}

// Prompt and FollowUp use the same idempotent durable inbox. The caller
// supplies a stable input identity and authorizes admission.
func (c *Conversation) Prompt(ctx context.Context, inputID string, message gopi.Message) (durable.ConversationTurn, error) {
	return c.store.EnqueueConversation(ctx, c.id, inputID, message)
}
func (c *Conversation) FollowUp(ctx context.Context, inputID string, message gopi.Message) (durable.ConversationTurn, error) {
	return c.Prompt(ctx, inputID, message)
}
func (c *Conversation) Turns(ctx context.Context, after int64, limit int) ([]durable.ConversationTurn, error) {
	return c.store.ConversationTurns(ctx, c.id, after, limit)
}
func (c *Conversation) Resume(ctx context.Context) error {
	return c.store.ResumeConversation(ctx, c.id)
}
func (c *Conversation) CancelPending(ctx context.Context, inputID string) error {
	return c.store.CancelConversationInput(ctx, c.id, inputID)
}

// History returns original successful messages, rather than the current
// potentially compacted model context.
func (c *Conversation) History(ctx context.Context) ([]gopi.Message, error) {
	return c.store.ConversationHistory(ctx, c.id)
}
func (c *Conversation) ApplyCompaction(ctx context.Context, spec durable.ContextCompaction) (durable.ContextChange, error) {
	return c.store.CompactConversation(ctx, c.id, spec)
}
func (c *Conversation) SwitchModel(ctx context.Context, spec durable.ModelSwitch) (durable.ContextChange, error) {
	return c.store.SwitchConversationModel(ctx, c.id, spec)
}

// CompactDurable uses a pinned summary model binding and a pre-dispatch
// ledger. The reconciler may recover a previously claimed response but
// must not blindly make another provider request.
func (c *Conversation) CompactDurable(ctx context.Context, spec durable.CompactionSpec, model ai.Compactor, reconcile durable.CompactionReconciler) (durable.ContextChange, error) {
	return c.store.GenerateCompaction(ctx, c.id, spec, model, reconcile)
}
